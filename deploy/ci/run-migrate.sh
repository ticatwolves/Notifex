#!/usr/bin/env bash
# Runs `migrate up` as a one-off ECS task and fails unless it exits 0
# (deploy-env.yml; ADR-019 slice 7).
#   run-migrate.sh <deploy.json> <task family> <expected core image>
# deploy.json is `terraform output -json deploy`. The task definition is the
# family's latest revision, just registered by the targeted apply; the
# script refuses to run it unless it carries the image being deployed.
set -euo pipefail

deploy_json=$1 family=$2 want_image=$3
timeout_min=${MIGRATE_TIMEOUT_MIN:-270} # a concurrent index build can take hours

cluster=$(jq -re .cluster "$deploy_json")
sg=$(jq -re .migrate_security_group "$deploy_json")
subnets=$(jq -re '.private_subnet_ids | join(",")' "$deploy_json")

td=$(aws ecs describe-task-definition --task-definition "$family" --query taskDefinition.taskDefinitionArn --output text)
image=$(aws ecs describe-task-definition --task-definition "$td" --query 'taskDefinition.containerDefinitions[0].image' --output text)
if [[ $image != "$want_image" ]]; then
  echo "::error::$td runs $image, not the image being deployed ($want_image)" >&2
  exit 1
fi

out=$(aws ecs run-task --cluster "$cluster" --task-definition "$td" --launch-type FARGATE \
  --started-by "deploy-${GITHUB_RUN_ID:-manual}" \
  --network-configuration "awsvpcConfiguration={subnets=[$subnets],securityGroups=[$sg],assignPublicIp=DISABLED}" \
  --output json)
if [[ $(jq '.failures | length' <<<"$out") != 0 ]]; then
  echo "::error::run-task failed: $(jq -c .failures <<<"$out")" >&2
  exit 1
fi
task=$(jq -re '.tasks[0].taskArn' <<<"$out")
echo "migrate task: $task ($td)"

deadline=$((SECONDS + timeout_min * 60))
while :; do
  status=$(aws ecs describe-tasks --cluster "$cluster" --tasks "$task" --query 'tasks[0].lastStatus' --output text)
  [[ $status == STOPPED ]] && break
  if ((SECONDS > deadline)); then
    echo "::error::migrate still $status after ${timeout_min}m; it keeps running, so stop it by hand if it must not finish" >&2
    exit 1
  fi
  sleep 15
done

desc=$(aws ecs describe-tasks --cluster "$cluster" --tasks "$task" --output json)
code=$(jq -r '.tasks[0].containers[0].exitCode // "none"' <<<"$desc")
if [[ $code != 0 ]]; then
  echo "::error::migrate exited $code: $(jq -r '.tasks[0].stoppedReason // ""' <<<"$desc") (logs: /notifex/${family%-migrate}/migrate)" >&2
  exit 1
fi
echo "migrate succeeded"
