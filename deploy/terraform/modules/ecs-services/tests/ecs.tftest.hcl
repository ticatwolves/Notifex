# Offline: mocked AWS provider; nothing is called.
mock_provider "aws" {
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::123456789012:role/mock" }
  }
  mock_resource "aws_ecs_task_definition" {
    defaults = { arn = "arn:aws:ecs:ap-south-1:123456789012:task-definition/mock:1" }
  }
  mock_resource "aws_service_discovery_service" {
    defaults = { arn = "arn:aws:servicediscovery:ap-south-1:123456789012:service/srv-mock" }
  }
}

variables {
  name                 = "notifex-staging"
  region               = "ap-south-1"
  vpc_id               = "vpc-1"
  private_subnet_ids   = ["subnet-p1", "subnet-p2"]
  private_subnet_cidrs = ["10.40.64.0/20", "10.40.80.0/20"]
  egress_subnet_ids    = ["subnet-e1", "subnet-e2"]
  core_image           = "123456789012.dkr.ecr.ap-south-1.amazonaws.com/notifex-staging/core@sha256:1111111111111111111111111111111111111111111111111111111111111111"
  web_image            = "123456789012.dkr.ecr.ap-south-1.amazonaws.com/notifex-staging/web@sha256:2222222222222222222222222222222222222222222222222222222222222222"
  task_role_arns = {
    api       = "arn:aws:iam::123456789012:role/api", dispatcher = "arn:aws:iam::123456789012:role/dispatcher",
    scheduler = "arn:aws:iam::123456789012:role/scheduler", tunnel = "arn:aws:iam::123456789012:role/tunnel",
    migrate   = "arn:aws:iam::123456789012:role/migrate"
  }
  execution_role_arns = {
    api       = "arn:aws:iam::123456789012:role/x-api", dispatcher = "arn:aws:iam::123456789012:role/x-dispatcher",
    scheduler = "arn:aws:iam::123456789012:role/x-scheduler", tunnel = "arn:aws:iam::123456789012:role/x-tunnel",
    migrate   = "arn:aws:iam::123456789012:role/x-migrate", web = "arn:aws:iam::123456789012:role/x-web",
    egress    = "arn:aws:iam::123456789012:role/x-egress"
  }
  service_env = {
    common     = { NOTIFEX_ENV = "staging", AWS_REGION = "ap-south-1" }
    api        = { DATABASE_URL = "postgres://notifex_app_login@db:5432/notifex" }
    dispatcher = { DATABASE_URL = "postgres://notifex_app_login@db:5432/notifex" }
    scheduler  = { DATABASE_URL = "postgres://notifex_scheduler_login@db:5432/notifex" }
    migrate    = { DATABASE_URL = "postgres://notifex_admin@db:5432/notifex", MIGRATE_MANAGE_ROLES = "true" }
  }
  service_secrets = {
    api        = { DATABASE_PASSWORD = "arn:secret:app" }
    dispatcher = { DATABASE_PASSWORD = "arn:secret:app" }
    scheduler  = { DATABASE_PASSWORD = "arn:secret:scheduler" }
    migrate    = { DATABASE_PASSWORD = "arn:secret:master:password::" }
  }
  min_tasks             = 2
  scheduler_tasks       = 2
  alb_security_group_id = "sg-alb"
  alb_arn_suffix        = "app/notifex-staging/abc"
  target_groups = {
    api_rest = { arn = "arn:aws:elasticloadbalancing:ap-south-1:123456789012:targetgroup/rest/1", arn_suffix = "targetgroup/rest/1" }
    api_grpc = { arn = "arn:aws:elasticloadbalancing:ap-south-1:123456789012:targetgroup/grpc/2", arn_suffix = "targetgroup/grpc/2" }
    web      = { arn = "arn:aws:elasticloadbalancing:ap-south-1:123456789012:targetgroup/web/3", arn_suffix = "targetgroup/web/3" }
  }
  db_security_group_id = "sg-db"
  dispatch_queue_names = ["notifex-staging-dispatch-email", "notifex-staging-dispatch-sms"]
  logs_kms_key_arn     = "arn:aws:kms:ap-south-1:123456789012:key/logs"
  console_origin       = "https://app.example.test"
  api_origin           = "https://api.example.test"
  otel_image           = "public.ecr.aws/aws-observability/aws-otel-collector@sha256:3333333333333333333333333333333333333333333333333333333333333333"
  metrics_namespace    = "Notifex/staging"
}

run "services_and_tasks" {
  command = apply
  assert {
    # .github/workflows/deploy-env.yml applies this address first (-target:
    # module.foundation.module.ecs.aws_ecs_task_definition.go["migrate"]),
    # then runs it; renaming it breaks deploys (make actions-lint checks the
    # module names).
    condition     = jsondecode(aws_ecs_task_definition.go["migrate"].container_definitions)[0].command == ["/app/migrate", "up"]
    error_message = "aws_ecs_task_definition.go[\"migrate\"] is the migrate one-off task."
  }
  assert {
    condition     = toset(keys(aws_ecs_service.go)) == toset(["api", "dispatcher", "scheduler", "egress"]) && aws_ecs_service.web.name == "web"
    error_message = "Five long-running services; migrate and the tunnel are task definitions only."
  }
  assert {
    condition     = contains(keys(aws_ecs_task_definition.go), "migrate") && !contains(keys(aws_ecs_task_definition.go), "operator")
    error_message = "A one-off task definition for migrate; no operator task (its stdout would carry the TOTP URI to CloudWatch, ADR-011)."
  }
  assert {
    condition     = alltrue([for t in concat(values(aws_ecs_task_definition.go), [aws_ecs_task_definition.web]) : t.runtime_platform[0].cpu_architecture == "ARM64"])
    error_message = "Fargate ARM64 (ADR-001)."
  }
  assert {
    condition     = aws_ecs_task_definition.go["egress"].task_role_arn == null && aws_ecs_task_definition.web.task_role_arn == null
    error_message = "No task role for the egress proxy or the console."
  }
  assert {
    condition     = alltrue([for s in values(aws_ecs_service.go) : !s.network_configuration[0].assign_public_ip]) && !aws_ecs_service.web.network_configuration[0].assign_public_ip
    error_message = "No task has a public IP."
  }
  assert {
    condition     = aws_ecs_service.go["egress"].network_configuration[0].subnets == toset(var.egress_subnet_ids) && alltrue([for k, s in aws_ecs_service.go : k == "egress" || s.network_configuration[0].subnets == toset(var.private_subnet_ids)])
    error_message = "The proxy runs in its own subnets; everything else in the app subnets."
  }
  assert {
    condition     = alltrue([for s in values(aws_ecs_service.go) : s.deployment_circuit_breaker[0].enable && s.deployment_circuit_breaker[0].rollback]) && aws_ecs_service.web.deployment_circuit_breaker[0].rollback
    error_message = "Every service rolls back a failed deployment."
  }
  assert {
    condition     = aws_ecs_service.go["scheduler"].desired_count == 2 && aws_ecs_service.go["api"].desired_count == 2
    error_message = "Desired counts follow the stage."
  }
}

run "containers" {
  command = apply
  assert {
    condition     = alltrue([for s, c in local.go_containers : c[0].image == var.core_image && c[0].readonlyRootFilesystem])
    error_message = "Go tasks run the pinned core image with a read-only root filesystem."
  }
  assert {
    condition     = local.go_containers.dispatcher[0].stopTimeout == 45
    error_message = "The dispatcher's stopTimeout covers its 30 s drain (ADR-019 slice 2)."
  }
  assert {
    condition     = one([for e in local.go_containers.dispatcher[0].environment : e.value if e.name == "EGRESS_PROXY_ADDR"]) == "egress.staging.notifex.internal:3128"
    error_message = "The dispatcher sends through the egress proxy."
  }
  assert {
    condition     = one([for e in local.go_containers.api[0].environment : e.value if e.name == "TRUST_CLIENT_IP_HEADER"]) == "true" && one([for e in local.go_containers.api[0].environment : e.value if e.name == "TRUSTED_PROXIES"]) == "10.40.64.0/20,10.40.80.0/20"
    error_message = "The api trusts the CloudFront header, and X-Forwarded-For only from the ALB and web subnets."
  }
  assert {
    condition     = alltrue([for s, c in local.go_containers : alltrue([for e in c[0].environment : !can(regex("(?i)(password|secret|pepper|token)", e.name)) || e.name == "MIGRATE_MANAGE_ROLES"])])
    error_message = "No secret travels as plain environment; secrets come from Secrets Manager."
  }
  assert {
    condition     = length(local.go_containers.egress[0].secrets) == 0 && length(local.go_containers.egress[0].environment) == 2
    error_message = "The proxy gets no secrets and no database config."
  }
  assert {
    condition     = one([for e in local.web_container[0].environment : e.value if e.name == "NOTIFEX_API_URL"]) == "http://api.staging.notifex.internal:8080"
    error_message = "The console calls the api privately, not through the edge."
  }
  assert {
    condition     = one([for e in local.web_container[0].environment : e.value if e.name == "CONSOLE_PUBLIC_API_URL"]) == var.api_origin
    error_message = "The console's code examples show the public API address."
  }
  assert {
    condition     = join(" ", slice(local.web_container[0].healthCheck.command, 0, 2)) == "CMD node"
    error_message = "The console image has no shell or wget, so its health check must run node directly."
  }
  assert {
    condition     = alltrue([for g in aws_cloudwatch_log_group.this : g.kms_key_id == var.logs_kms_key_arn])
    error_message = "Every log group is encrypted with the logs CMK."
  }
}

# The ADOT sidecar (ADR-019 slice 9).
run "telemetry" {
  command = apply
  assert {
    condition     = toset([for s, c in local.go_containers : s if length(c) == 2]) == toset(["api", "dispatcher", "scheduler"])
    error_message = "Exactly the api, dispatcher and scheduler carry a sidecar (the egress proxy has no task role to send with)."
  }
  assert {
    condition = alltrue([for s in ["api", "dispatcher", "scheduler"] : (
      local.go_containers[s][1].name == "otel" && local.go_containers[s][1].image == var.otel_image &&
      !local.go_containers[s][1].essential && local.go_containers[s][1].readonlyRootFilesystem &&
      local.go_containers[s][0].essential
    )])
    error_message = "The sidecar is the pinned collector, non-essential (its crash never stops the service) and read-only."
  }
  assert {
    condition = alltrue([for s in ["api", "dispatcher", "scheduler"] : (
      local.go_containers[s][1].memory <= merge(local.services, local.one_off)[s].memory / 4
    )])
    error_message = "The sidecar is capped at a quarter of the task's memory."
  }
  assert {
    condition = alltrue([for s in ["api", "dispatcher", "scheduler"] : (
      one([for e in local.go_containers[s][0].environment : e.value if e.name == "OTEL_EXPORTER_OTLP_ENDPOINT"]) == "http://127.0.0.1:4317"
    )]) && length([for e in local.go_containers.egress[0].environment : e if e.name == "OTEL_EXPORTER_OTLP_ENDPOINT"]) == 0
    error_message = "Services with a sidecar send traces to it on localhost; the proxy has none to send to."
  }
  assert {
    condition = alltrue([for s in ["api", "dispatcher", "scheduler"] : (
      strcontains(local.go_containers[s][1].environment[0].value, "service: ${s}") &&
      strcontains(local.go_containers[s][1].environment[0].value, "namespace: Notifex/staging") &&
      strcontains(local.go_containers[s][1].environment[0].value, "log_group_name: /notifex/notifex-staging/metrics")
    )])
    error_message = "Each sidecar labels its own service and writes to the environment's namespace and metrics log group."
  }
  assert {
    # No declared dimension can carry a tenant or a request: only the
    # service and the bounded labels outcome and table.
    condition     = toset(flatten([for d in local.metric_declarations : d.dimensions])) == toset(["service", "outcome", "table"])
    error_message = "Metric dimensions are service, outcome and table only."
  }
  assert {
    condition     = !strcontains(local.metrics_allowlist, "tenant") && !strcontains(join(",", flatten([for d in local.metric_declarations : d.metrics])), "tenant")
    error_message = "No tenant-labelled series is exported."
  }
  assert {
    condition = alltrue([for k in ["client.address", "user_agent.original", "url.full", "url.query"] : (
      strcontains(local.go_containers.api[1].environment[0].value, "- key: ${k}\n        action: delete")
    )]) && strcontains(local.go_containers.api[1].environment[0].value, "processors: [memory_limiter, attributes/strip, batch]")
    error_message = "Spans lose the client's address, user agent and full URLs before they leave the task."
  }
  assert {
    condition     = aws_cloudwatch_log_group.metrics.name == "/notifex/notifex-staging/metrics" && aws_cloudwatch_log_group.metrics.kms_key_id == var.logs_kms_key_arn && aws_cloudwatch_log_group.metrics.retention_in_days <= 7
    error_message = "The metrics log group is encrypted and short-lived (CloudWatch keeps the extracted metrics)."
  }
}

run "network_paths" {
  command = apply
  assert {
    condition     = aws_vpc_security_group_ingress_rule.svc["dispatcher_px"].from_port == 3128 && length([for r in aws_vpc_security_group_ingress_rule.svc : r if r.security_group_id == aws_security_group.svc["egress"].id]) == 1
    error_message = "Only the dispatcher reaches the proxy."
  }
  assert {
    condition = { for k, r in aws_vpc_security_group_ingress_rule.svc : k => [r.security_group_id, r.referenced_security_group_id, r.from_port] } == {
      alb_api_rest  = [aws_security_group.svc["api"].id, "sg-alb", 8080]
      alb_api_grpc  = [aws_security_group.svc["api"].id, "sg-alb", 9090]
      web_api       = [aws_security_group.svc["api"].id, aws_security_group.svc["web"].id, 8080]
      alb_web       = [aws_security_group.svc["web"].id, "sg-alb", 3000]
      dispatcher_px = [aws_security_group.svc["egress"].id, aws_security_group.svc["dispatcher"].id, 3128]
    }
    error_message = "Task ingress is exactly: ALB to api and web, web to api, dispatcher to the proxy."
  }
  assert {
    condition     = !contains(keys(aws_vpc_security_group_egress_rule.db), "egress") && !contains(keys(aws_vpc_security_group_egress_rule.db), "web")
    error_message = "Neither the proxy nor the console can reach Postgres."
  }
  assert {
    condition     = toset(keys(aws_vpc_security_group_egress_rule.https)) == toset(["api", "dispatcher", "scheduler", "migrate", "tunnel", "web"]) && alltrue([for r in aws_vpc_security_group_egress_rule.https : r.from_port == 443 && r.to_port == 443])
    error_message = "The open-internet rule is 443 only, for exactly these services (the Trivy AWS-0104 exception relies on it)."
  }
  assert {
    condition     = alltrue([for r in concat(values(aws_vpc_security_group_egress_rule.db), values(aws_vpc_security_group_egress_rule.alb), [aws_vpc_security_group_egress_rule.web_api, aws_vpc_security_group_egress_rule.dispatcher_proxy]) : r.referenced_security_group_id != null && r.cidr_ipv4 == null])
    error_message = "Every other egress rule names a security group."
  }
  assert {
    condition     = toset([for r in aws_vpc_security_group_egress_rule.proxy_out : "${r.from_port}-${r.to_port}"]) == toset(["443-443", "25-25", "465-465", "587-587", "1024-65535"])
    error_message = "The proxy reaches the internet on egress.AllowedPort's ports only."
  }
}

run "scaling" {
  command = apply
  assert {
    condition     = aws_ecs_service.go["dispatcher"].capacity_provider_strategy == toset([{ capacity_provider = "FARGATE", base = 2, weight = 1 }, { capacity_provider = "FARGATE_SPOT", base = 0, weight = 3 }])
    error_message = "Dispatcher: on-demand base of min_tasks, Spot above it."
  }
  assert {
    condition     = alltrue([for k, s in aws_ecs_service.go : k == "dispatcher" || alltrue([for c in s.capacity_provider_strategy : c.capacity_provider == "FARGATE"])])
    error_message = "Only the dispatcher runs on Spot."
  }
  assert {
    condition     = strcontains(jsonencode(aws_appautoscaling_policy.dispatcher_age.target_tracking_scaling_policy_configuration), "MAX([q0,q1])")
    error_message = "The dispatcher scales on the oldest message across all its queues."
  }
  assert {
    condition     = alltrue([for t in aws_appautoscaling_target.this : t.min_capacity == 2])
    error_message = "Autoscaling never goes below the stage's minimum."
  }
}

run "images_must_be_pinned" {
  command = plan
  variables { core_image = "123456789012.dkr.ecr.ap-south-1.amazonaws.com/notifex-staging/core:latest" }
  expect_failures = [var.core_image]
}

run "collector_must_be_pinned" {
  command = plan
  variables { otel_image = "public.ecr.aws/aws-observability/aws-otel-collector:latest" }
  expect_failures = [var.otel_image]
}

# Logs are kept at most 7 days (owner decision, ADR-019).
run "logs_kept_at_most_7_days" {
  assert {
    condition     = alltrue([for g in aws_cloudwatch_log_group.this : g.retention_in_days <= 7]) && aws_cloudwatch_log_group.metrics.retention_in_days <= 7
    error_message = "Service and metrics logs are kept at most 7 days."
  }
}

run "longer_retention_is_refused" {
  command = plan
  variables { log_retention_days = 30 }
  expect_failures = [var.log_retention_days]
}

# The database tunnel (ADR-011 amendment, 2026-12-17): people start it on
# demand and port-forward to Postgres through ECS Exec.
run "tunnel" {
  command = apply
  assert {
    condition     = !contains(keys(aws_ecs_service.go), "tunnel") && aws_ecs_task_definition.tunnel.family == "notifex-staging-tunnel"
    error_message = "The tunnel is a task definition only: nothing keeps it running."
  }
  assert {
    condition     = jsondecode(aws_ecs_task_definition.tunnel.container_definitions)[0].command == ["sleep", "3600"]
    error_message = "The tunnel runs only sleep and stops itself after the lifetime."
  }
  assert {
    condition     = jsondecode(aws_ecs_task_definition.tunnel.container_definitions)[0].linuxParameters.initProcessEnabled == true
    error_message = "ECS Exec needs an init process to reap its sessions."
  }
  assert {
    condition     = !can(jsondecode(aws_ecs_task_definition.tunnel.container_definitions)[0].secrets) && !can(jsondecode(aws_ecs_task_definition.tunnel.container_definitions)[0].environment)
    error_message = "The tunnel holds no secrets and no configuration."
  }
  assert {
    condition     = can(regex("@sha256:[0-9a-f]{64}$", jsondecode(aws_ecs_task_definition.tunnel.container_definitions)[0].image))
    error_message = "The tunnel image is pinned by digest."
  }
  assert {
    condition     = aws_ecs_cluster.this.configuration[0].execute_command_configuration[0].logging == "NONE"
    error_message = "ECS Exec output is never logged: an interactive session could print a secret."
  }
  assert {
    condition     = alltrue([for s in aws_ecs_service.go : s.enable_execute_command == false]) && aws_ecs_service.web.enable_execute_command == false
    error_message = "No service allows ECS Exec; only the tunnel task does (RunTask enables it per task)."
  }
  assert {
    # Its only egress: Postgres, and 443 for the Session Manager channel.
    condition = (
      contains(keys(aws_vpc_security_group_egress_rule.db), "tunnel") && contains(keys(aws_vpc_security_group_egress_rule.https), "tunnel") &&
      length([for r in concat(values(aws_vpc_security_group_egress_rule.alb), values(aws_vpc_security_group_egress_rule.proxy_out), [aws_vpc_security_group_egress_rule.web_api, aws_vpc_security_group_egress_rule.dispatcher_proxy]) : r if r.security_group_id == aws_security_group.svc["tunnel"].id]) == 0
    )
    error_message = "The tunnel reaches Postgres and the Session Manager endpoint (443), nothing else."
  }
  assert {
    condition     = length([for k, r in aws_vpc_security_group_ingress_rule.svc : k if r.security_group_id == aws_security_group.svc["tunnel"].id]) == 0
    error_message = "Nothing can connect to the tunnel task: the session is outbound through Session Manager."
  }
}

run "tunnel_lifetime_is_bounded" {
  command = plan
  variables { tunnel_lifetime_seconds = 86400 }
  expect_failures = [var.tunnel_lifetime_seconds]
}

run "tunnel_image_must_be_pinned" {
  command = plan
  variables { tunnel_image = "public.ecr.aws/amazonlinux/amazonlinux:2023-minimal" }
  expect_failures = [var.tunnel_image]
}
