# ECS on Fargate ARM64 (docs/10 §8, ADR-019 slice 6): one cluster, the
# long-running services (api, web, dispatcher, scheduler, egress), task
# definitions for the one-off tasks (migrate, and the database tunnel people
# start on demand), their security groups, private DNS for service-to-service calls, and autoscaling. The
# api, dispatcher and scheduler carry an ADOT collector sidecar (slice 9).

terraform {
  required_version = ">= 1.11"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 6.0" }
  }
}

locals {
  namespace = "${replace(var.name, "notifex-", "")}.notifex.internal"
  api_host  = "api.${local.namespace}"
  egress    = "egress.${local.namespace}:3128"

  ops_health = ["CMD", "/app/healthcheck", "http://127.0.0.1:9100/healthz"]
  # The console image has no shell or wget, only node.
  web_health = ["CMD", "node", "-e", "fetch('http://127.0.0.1:3000/healthz').then(r=>process.exit(r.ok?0:1),()=>process.exit(1))"]

  # ---- Telemetry sidecar (ADR-019 slice 9). The egress proxy has no task
  # role (no AWS credentials), so no sidecar: its health is alarmed from
  # Container Insights instead.
  telemetry_services = ["api", "dispatcher", "scheduler"]
  metrics_log_group  = "/notifex/${var.name}/metrics"
  # Series kept from each task's Prometheus endpoint. Every dimension set is
  # declared: no tenant or per-request label can become a CloudWatch metric.
  metrics_allowlist = "notifex_(build_info|crypto_dek_unwrap_errors_total|outbox_lag_seconds|scheduler_leader|scheduler_job_failures_total|queue_poison_total|trigger_requests_total|dispatch_outcomes_total|partition_coverage_days)"
  metric_declarations = [
    { dimensions = ["service"], metrics = ["^notifex_build_info$", "^notifex_crypto_dek_unwrap_errors_total$", "^notifex_outbox_lag_seconds$", "^notifex_scheduler_leader$", "^notifex_scheduler_job_failures_total$", "^notifex_queue_poison_total$", "^notifex_trigger_requests_total$"] },
    { dimensions = ["service", "outcome"], metrics = ["^notifex_dispatch_outcomes_total$"] },
    { dimensions = ["service", "table"], metrics = ["^notifex_partition_coverage_days$"] },
  ]
  otel_env = { OTEL_EXPORTER_OTLP_ENDPOINT = "http://127.0.0.1:4317" }
  # Span attributes dropped before X-Ray: personal data (client address,
  # user agent) and URLs whose query strings may carry tokens. Current and
  # older semantic-convention names.
  strip_span_attributes = [
    "client.address", "client.port", "network.peer.address", "network.peer.port", "net.peer.ip", "net.sock.peer.addr", "http.client_ip",
    "user_agent.original", "http.user_agent", "url.full", "url.query", "http.url", "http.target",
  ]

  # Per-service shape. "command" overrides the image's CMD; stop is
  # ECS stopTimeout (the dispatcher drains for 30 s, ADR-019 slice 2).
  services = {
    api = {
      command = ["/app/api"], cpu = 512, memory = 1024, ports = [8080, 9090], stop = 30, subnets = "private"
      env = merge(var.service_env.common, var.service_env.api, local.otel_env, {
        TRUSTED_PROXIES        = join(",", var.private_subnet_cidrs)
        TRUST_CLIENT_IP_HEADER = "true"
        CONSOLE_BASE_URL       = var.console_origin
        PUBLIC_API_URL         = var.api_origin
      })
    }
    dispatcher = {
      command = ["/app/dispatcher"], cpu = 512, memory = 1024, ports = [], stop = 45, subnets = "private"
      env     = merge(var.service_env.common, var.service_env.dispatcher, local.otel_env, { EGRESS_PROXY_ADDR = local.egress, PUBLIC_API_URL = var.api_origin })
    }
    scheduler = {
      command = ["/app/scheduler"], cpu = 256, memory = 512, ports = [], stop = 30, subnets = "private"
      env     = merge(var.service_env.common, var.service_env.scheduler, local.otel_env)
    }
    egress = {
      command = ["/app/egress"], cpu = 256, memory = 512, ports = [3128], stop = 30, subnets = "egress"
      env     = { NOTIFEX_ENV = var.service_env.common.NOTIFEX_ENV, EGRESS_LISTEN_ADDR = ":3128" }
    }
  }
  one_off = {
    migrate = {
      command = ["/app/migrate", "up"], cpu = 256, memory = 512
      env     = merge(var.service_env.common, var.service_env.migrate)
    }
  }

  log_config = { for s in concat(keys(local.services), keys(local.one_off), ["web", "tunnel"]) : s => {
    logDriver = "awslogs"
    options = {
      "awslogs-group"         = "/notifex/${var.name}/${s}"
      "awslogs-region"        = var.region
      "awslogs-stream-prefix" = s
    }
  } }

  otel_containers = { for s in local.telemetry_services : s => {
    name                   = "otel"
    image                  = var.otel_image
    essential              = false # a collector crash loses metrics, never the service
    readonlyRootFilesystem = true
    memory                 = 128
    memoryReservation      = 64
    environment = [{
      name = "AOT_CONFIG_CONTENT"
      value = templatefile("${path.module}/otel-config.yaml.tftpl", {
        service               = s, ops_port = 9100, allowlist = local.metrics_allowlist, declarations = local.metric_declarations,
        strip_span_attributes = local.strip_span_attributes,
        region                = var.region, namespace = var.metrics_namespace, log_group = local.metrics_log_group,
      })
    }]
    logConfiguration = merge(local.log_config[s], { options = merge(local.log_config[s].options, { "awslogs-stream-prefix" = "otel" }) })
  } }

  go_containers = { for s, c in merge(local.services, local.one_off) : s => concat([{
    name                   = s
    image                  = var.core_image
    command                = c.command
    essential              = true
    readonlyRootFilesystem = true
    portMappings           = [for p in lookup(c, "ports", []) : { containerPort = p, protocol = "tcp" }]
    environment            = [for k in sort(keys(c.env)) : { name = k, value = c.env[k] }]
    secrets                = [for k in sort(keys(lookup(var.service_secrets, s, {}))) : { name = k, valueFrom = var.service_secrets[s][k] }]
    healthCheck            = contains(keys(local.services), s) ? { command = local.ops_health, interval = 15, timeout = 5, retries = 3, startPeriod = 20 } : null
    stopTimeout            = lookup(c, "stop", 30)
    logConfiguration       = local.log_config[s]
  }], contains(local.telemetry_services, s) ? [local.otel_containers[s]] : []) }

  # The database tunnel (ADR-011 amendment, 2026-12-17): a task people start
  # on demand and reach with ECS Exec port forwarding, to run cmd/operator
  # and psql from their own terminal. It runs nothing but sleep, holds no
  # secrets, and stops itself after an hour. ECS Exec needs a writable root
  # filesystem for its agent, and an init process to reap its sessions.
  tunnel_container = [{
    name                   = "tunnel"
    image                  = var.tunnel_image
    command                = ["sleep", tostring(var.tunnel_lifetime_seconds)]
    essential              = true
    readonlyRootFilesystem = false
    linuxParameters        = { initProcessEnabled = true }
    logConfiguration       = local.log_config.tunnel
  }]

  web_container = [{
    name         = "web"
    image        = var.web_image
    essential    = true
    portMappings = [{ containerPort = 3000, protocol = "tcp" }]
    environment = [
      { name = "CONSOLE_ORIGINS", value = var.console_origin },
      { name = "CONSOLE_PUBLIC_API_URL", value = var.api_origin },
      { name = "NOTIFEX_API_URL", value = "http://${local.api_host}:8080" },
    ]
    healthCheck      = { command = local.web_health, interval = 15, timeout = 5, retries = 3, startPeriod = 20 }
    stopTimeout      = 30
    logConfiguration = local.log_config.web
  }]
}

resource "aws_ecs_cluster" "this" {
  name = var.name
  # ECS Exec is used only by the tunnel. Its session output is never logged:
  # an interactive session could print a secret (ADR-011).
  configuration {
    execute_command_configuration {
      logging = "NONE"
    }
  }
  setting {
    name  = "containerInsights"
    value = "enhanced"
  }
}

resource "aws_ecs_cluster_capacity_providers" "this" {
  cluster_name       = aws_ecs_cluster.this.name
  capacity_providers = ["FARGATE", "FARGATE_SPOT"]
  default_capacity_provider_strategy {
    capacity_provider = "FARGATE"
    weight            = 1
  }
}

resource "aws_cloudwatch_log_group" "this" {
  for_each          = local.log_config
  name              = each.value.options["awslogs-group"]
  retention_in_days = var.log_retention_days
  kms_key_id        = var.logs_kms_key_arn
}

# Embedded-metric documents from the sidecars: CloudWatch extracts the
# metrics; the documents themselves need only short retention.
resource "aws_cloudwatch_log_group" "metrics" {
  name              = local.metrics_log_group
  retention_in_days = 3
  kms_key_id        = var.logs_kms_key_arn
}

# ---- Private DNS: web -> api, dispatcher -> egress.

resource "aws_service_discovery_private_dns_namespace" "this" {
  name = local.namespace
  vpc  = var.vpc_id
}

resource "aws_service_discovery_service" "this" {
  for_each = toset(["api", "egress"])
  name     = each.key
  dns_config {
    namespace_id   = aws_service_discovery_private_dns_namespace.this.id
    routing_policy = "MULTIVALUE"
    dns_records {
      type = "A"
      ttl  = 10
    }
  }
  health_check_custom_config {}
}

# ---- Task definitions

resource "aws_ecs_task_definition" "go" {
  for_each                 = local.go_containers
  family                   = "${var.name}-${each.key}"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = merge(local.services, local.one_off)[each.key].cpu
  memory                   = merge(local.services, local.one_off)[each.key].memory
  execution_role_arn       = var.execution_role_arns[each.key]
  # No task role for the egress proxy: nothing in it can call AWS.
  task_role_arn         = lookup(var.task_role_arns, each.key, null)
  container_definitions = jsonencode(each.value)
  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "ARM64"
  }
}

resource "aws_ecs_task_definition" "tunnel" {
  family                   = "${var.name}-tunnel"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512
  execution_role_arn       = var.execution_role_arns["tunnel"]
  task_role_arn            = var.task_role_arns["tunnel"]
  container_definitions    = jsonencode(local.tunnel_container)
  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "ARM64"
  }
}

resource "aws_ecs_task_definition" "web" {
  family                   = "${var.name}-web"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = 256
  memory                   = 512
  execution_role_arn       = var.execution_role_arns["web"]
  container_definitions    = jsonencode(local.web_container)
  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "ARM64"
  }
}

# ---- Security groups

resource "aws_security_group" "svc" {
  for_each    = toset(concat(keys(local.services), keys(local.one_off), ["web", "tunnel"]))
  name        = "${var.name}-${each.key}"
  description = "Notifex ${each.key} tasks"
  vpc_id      = var.vpc_id
}

locals {
  # Ingress: who may reach each service, and on which port.
  ingress = {
    alb_api_rest  = { sg = "api", from = var.alb_security_group_id, port = 8080 }
    alb_api_grpc  = { sg = "api", from = var.alb_security_group_id, port = 9090 }
    web_api       = { sg = "api", from = aws_security_group.svc["web"].id, port = 8080 }
    alb_web       = { sg = "web", from = var.alb_security_group_id, port = 3000 }
    dispatcher_px = { sg = "egress", from = aws_security_group.svc["dispatcher"].id, port = 3128 }
  }
  db_clients = ["api", "dispatcher", "scheduler", "migrate", "tunnel"]
}

resource "aws_vpc_security_group_ingress_rule" "svc" {
  for_each                     = local.ingress
  security_group_id            = aws_security_group.svc[each.value.sg].id
  referenced_security_group_id = each.value.from
  from_port                    = each.value.port
  to_port                      = each.value.port
  ip_protocol                  = "tcp"
  description                  = each.key
}

# The ALB reaches only the api and web.
resource "aws_vpc_security_group_egress_rule" "alb" {
  for_each                     = { api_rest = ["api", 8080], api_grpc = ["api", 9090], web = ["web", 3000] }
  security_group_id            = var.alb_security_group_id
  referenced_security_group_id = aws_security_group.svc[each.value[0]].id
  from_port                    = each.value[1]
  to_port                      = each.value[1]
  ip_protocol                  = "tcp"
  description                  = "to ${each.key}"
}

# Every Go task but the proxy calls AWS APIs (through NAT or endpoints) on
# 443, and pulls its image the same way. The tunnel needs 443 for the
# Session Manager channel; it reaches nothing else but the database.
resource "aws_vpc_security_group_egress_rule" "https" {
  for_each          = toset(concat(local.db_clients, ["web"]))
  security_group_id = aws_security_group.svc[each.key].id
  cidr_ipv4         = "0.0.0.0/0"
  from_port         = 443
  to_port           = 443
  ip_protocol       = "tcp"
  description       = "AWS APIs and image pulls"
}

resource "aws_vpc_security_group_egress_rule" "db" {
  for_each                     = toset(local.db_clients)
  security_group_id            = aws_security_group.svc[each.key].id
  referenced_security_group_id = var.db_security_group_id
  from_port                    = 5432
  to_port                      = 5432
  ip_protocol                  = "tcp"
  description                  = "Postgres"
}

resource "aws_vpc_security_group_egress_rule" "web_api" {
  security_group_id            = aws_security_group.svc["web"].id
  referenced_security_group_id = aws_security_group.svc["api"].id
  from_port                    = 8080
  to_port                      = 8080
  ip_protocol                  = "tcp"
  description                  = "console to api"
}

resource "aws_vpc_security_group_egress_rule" "dispatcher_proxy" {
  security_group_id            = aws_security_group.svc["dispatcher"].id
  referenced_security_group_id = aws_security_group.svc["egress"].id
  from_port                    = 3128
  to_port                      = 3128
  ip_protocol                  = "tcp"
  description                  = "third-party sends through the egress proxy"
}

# The proxy reaches the internet on egress.AllowedPort's ports. A security
# group can't deny, so the subnet's network ACL keeps it off the VPC.
resource "aws_vpc_security_group_egress_rule" "proxy_out" {
  for_each          = { https = [443, 443], smtp = [25, 25], smtps = [465, 465], submission = [587, 587], high = [1024, 65535] }
  security_group_id = aws_security_group.svc["egress"].id
  cidr_ipv4         = "0.0.0.0/0"
  from_port         = each.value[0]
  to_port           = each.value[1]
  ip_protocol       = "tcp"
  description       = each.key
}

# ---- Services

resource "aws_ecs_service" "go" {
  for_each                           = local.services
  name                               = each.key
  cluster                            = aws_ecs_cluster.this.id
  task_definition                    = aws_ecs_task_definition.go[each.key].arn
  desired_count                      = each.key == "scheduler" ? var.scheduler_tasks : var.min_tasks
  deployment_minimum_healthy_percent = 100
  deployment_maximum_percent         = 200
  enable_execute_command             = false
  propagate_tags                     = "SERVICE"
  health_check_grace_period_seconds  = each.key == "api" ? 60 : null
  wait_for_steady_state              = false

  dynamic "capacity_provider_strategy" {
    for_each = each.key == "dispatcher" ? [
      { provider = "FARGATE", base = var.min_tasks, weight = 1 },
      { provider = "FARGATE_SPOT", base = 0, weight = var.dispatcher_spot_weight },
      ] : [
      { provider = "FARGATE", base = 0, weight = 1 },
    ]
    content {
      capacity_provider = capacity_provider_strategy.value.provider
      base              = capacity_provider_strategy.value.base
      weight            = capacity_provider_strategy.value.weight
    }
  }

  network_configuration {
    subnets          = each.value.subnets == "egress" ? var.egress_subnet_ids : var.private_subnet_ids
    security_groups  = [aws_security_group.svc[each.key].id]
    assign_public_ip = false
  }

  deployment_circuit_breaker {
    enable   = true
    rollback = true
  }

  dynamic "load_balancer" {
    for_each = each.key == "api" ? { api_rest = 8080, api_grpc = 9090 } : {}
    content {
      target_group_arn = var.target_groups[load_balancer.key].arn
      container_name   = "api"
      container_port   = load_balancer.value
    }
  }

  dynamic "service_registries" {
    for_each = contains(["api", "egress"], each.key) ? [1] : []
    content {
      registry_arn = aws_service_discovery_service.this[each.key].arn
    }
  }

  lifecycle {
    ignore_changes = [desired_count] # autoscaling owns it
  }
}

resource "aws_ecs_service" "web" {
  name                               = "web"
  cluster                            = aws_ecs_cluster.this.id
  task_definition                    = aws_ecs_task_definition.web.arn
  desired_count                      = var.min_tasks
  launch_type                        = "FARGATE"
  deployment_minimum_healthy_percent = 100
  deployment_maximum_percent         = 200
  enable_execute_command             = false
  propagate_tags                     = "SERVICE"
  health_check_grace_period_seconds  = 60

  network_configuration {
    subnets          = var.private_subnet_ids
    security_groups  = [aws_security_group.svc["web"].id]
    assign_public_ip = false
  }
  deployment_circuit_breaker {
    enable   = true
    rollback = true
  }
  load_balancer {
    target_group_arn = var.target_groups.web.arn
    container_name   = "web"
    container_port   = 3000
  }
  lifecycle {
    ignore_changes = [desired_count]
  }
}

# ---- Autoscaling (docs/10 §8)

locals {
  scaled = { api = aws_ecs_service.go["api"].name, dispatcher = aws_ecs_service.go["dispatcher"].name, egress = aws_ecs_service.go["egress"].name, web = aws_ecs_service.web.name }
}

resource "aws_appautoscaling_target" "this" {
  for_each           = local.scaled
  service_namespace  = "ecs"
  scalable_dimension = "ecs:service:DesiredCount"
  resource_id        = "service/${aws_ecs_cluster.this.name}/${each.value}"
  min_capacity       = var.min_tasks
  max_capacity       = var.max_tasks[each.key]
}

resource "aws_appautoscaling_policy" "cpu" {
  for_each           = toset(["api", "web", "egress"])
  name               = "${var.name}-${each.key}-cpu"
  policy_type        = "TargetTrackingScaling"
  service_namespace  = "ecs"
  scalable_dimension = "ecs:service:DesiredCount"
  resource_id        = aws_appautoscaling_target.this[each.key].resource_id
  target_tracking_scaling_policy_configuration {
    target_value = 60
    predefined_metric_specification {
      predefined_metric_type = "ECSServiceAverageCPUUtilization"
    }
  }
}

resource "aws_appautoscaling_policy" "api_requests" {
  name               = "${var.name}-api-requests"
  policy_type        = "TargetTrackingScaling"
  service_namespace  = "ecs"
  scalable_dimension = "ecs:service:DesiredCount"
  resource_id        = aws_appautoscaling_target.this["api"].resource_id
  target_tracking_scaling_policy_configuration {
    target_value = 1000
    predefined_metric_specification {
      predefined_metric_type = "ALBRequestCountPerTarget"
      resource_label         = "${var.alb_arn_suffix}/${var.target_groups.api_rest.arn_suffix}"
    }
  }
}

# The dispatcher scales on the oldest message across its queues: one slow
# channel is enough to add tasks (ADR-019 §6).
resource "aws_appautoscaling_policy" "dispatcher_age" {
  name               = "${var.name}-dispatcher-queue-age"
  policy_type        = "TargetTrackingScaling"
  service_namespace  = "ecs"
  scalable_dimension = "ecs:service:DesiredCount"
  resource_id        = aws_appautoscaling_target.this["dispatcher"].resource_id
  target_tracking_scaling_policy_configuration {
    target_value       = 30
    scale_in_cooldown  = 300
    scale_out_cooldown = 60
    customized_metric_specification {
      dynamic "metrics" {
        for_each = var.dispatch_queue_names
        content {
          id          = "q${metrics.key}"
          return_data = false
          metric_stat {
            stat = "Maximum"
            metric {
              namespace   = "AWS/SQS"
              metric_name = "ApproximateAgeOfOldestMessage"
              dimensions {
                name  = "QueueName"
                value = metrics.value
              }
            }
          }
        }
      }
      metrics {
        id          = "oldest"
        label       = "Oldest dispatch message (s)"
        expression  = "MAX([${join(",", [for i, _ in var.dispatch_queue_names : "q${i}"])}])"
        return_data = true
      }
    }
  }
}
