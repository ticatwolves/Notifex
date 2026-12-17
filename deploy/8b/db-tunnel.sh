#!/usr/bin/env bash
# Opens a tunnel from localhost:$TUNNEL_PORT (default 15432) to the private
# Postgres, for operator.sh and psql.sh (ADR-011 amendment, 2026-12-17).
# It starts the tunnel task, port-forwards through ECS Exec and stops the
# task when you press Ctrl-C. The task stops itself after an hour anyway.
# Needs the Session Manager plugin, and a profile that assumes the
# operator-access role with MFA.
#   AWS_PROFILE=<operator-access profile> deploy/8b/db-tunnel.sh staging|prod
# TUNNEL_DB_HOST=<endpoint> targets another instance in the database's
# security group instead (the restore drill's copy), and TUNNEL_PORT=<port>
# lets a second tunnel run beside the first.
source "$(dirname "$0")/lib.sh"
env=$(env_arg "${1:-}")
need aws jq session-manager-plugin
a=$(operator_session "$env")
! tunnel_up "$TUNNEL_PORT" || die "something already listens on localhost:$TUNNEL_PORT (another tunnel?); set TUNNEL_PORT to use another port"

cluster=$(jq -r .cluster <<<"$a")
who=$(aws sts get-caller-identity --query Arn --output text)
say "Starting the tunnel task in $cluster"
net=$(jq -c '{awsvpcConfiguration: {subnets: .tunnel.subnet_ids, securityGroups: [.tunnel.security_group], assignPublicIp: "DISABLED"}}' <<<"$a")
task=$(aws ecs run-task --cluster "$cluster" --task-definition "$(jq -r .tunnel.family <<<"$a")" \
  --launch-type FARGATE --enable-execute-command --network-configuration "$net" \
  --started-by "db-tunnel" --query 'tasks[0].taskArn' --output text)
[[ $task == arn:* ]] || die "run-task returned no task"
stop_task() {
  if aws ecs stop-task --cluster "$cluster" --task "$task" --reason "db-tunnel closed by $who" >/dev/null; then
    echo "tunnel task stopped"
  else
    echo "could not stop $task: stop it in the console (it stops itself within an hour)" >&2
  fi
}
trap stop_task EXIT
ok "task ${task##*/}"

# Wait for the task, then for its ECS Exec agent (about a minute).
aws ecs wait tasks-running --cluster "$cluster" --tasks "$task"
for _ in $(seq 1 36); do
  c=$(aws ecs describe-tasks --cluster "$cluster" --tasks "$task" --output json | jq '.tasks[0].containers[] | select(.name == "tunnel")')
  agent=$(jq -r '.managedAgents[]? | select(.name == "ExecuteCommandAgent") | .lastStatus' <<<"$c")
  [[ $agent == RUNNING ]] && break
  sleep 5
done
[[ $agent == RUNNING ]] || die "the ECS Exec agent didn't start (status: ${agent:-none})"
runtime=$(jq -r .runtimeId <<<"$c")
ok "ECS Exec agent running"

host=${TUNNEL_DB_HOST:-$(jq -r .db_address <<<"$a")}
[[ $host == *.rds.amazonaws.com ]] || die "TUNNEL_DB_HOST must be an RDS endpoint (*.rds.amazonaws.com)"
params=$(jq -nc --arg h "$host" --arg p "$(jq -r .db_port <<<"$a")" --arg l "$TUNNEL_PORT" \
  '{host: [$h], portNumber: [$p], localPortNumber: [$l]}')
say "Tunnel open: localhost:$TUNNEL_PORT -> $host; Ctrl-C closes it and stops the task"
echo "  In another terminal: deploy/8b/operator.sh $env create -email <email>  or  deploy/8b/psql.sh $env"
# Not exec: the trap must stop the task when the session ends.
aws ssm start-session --target "ecs:${cluster}_${task##*/}_${runtime}" \
  --document-name AWS-StartPortForwardingSessionToRemoteHost --parameters "$params"
