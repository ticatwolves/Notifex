#!/usr/bin/env bash
# Waits until every service runs the image being deployed (deploy-env.yml;
# ADR-019 slice 7). Fails as soon as one deployment fails: the circuit
# breaker has then rolled that service back to its previous revision.
#   wait-services.sh <deploy.json>     (CORE_IMAGE and WEB_IMAGE in the environment)
set -euo pipefail

deploy_json=$1
timeout_min=${WAIT_TIMEOUT_MIN:-30}
: "${CORE_IMAGE:?}" "${WEB_IMAGE:?}"
cluster=$(jq -re .cluster "$deploy_json")
mapfile -t services < <(jq -re '.services[]' "$deploy_json")

deadline=$((SECONDS + timeout_min * 60))
while :; do
  pending=()
  desc=$(aws ecs describe-services --cluster "$cluster" --services "${services[@]}" --output json)
  for svc in "${services[@]}"; do
    want=$CORE_IMAGE
    [[ $svc == web ]] && want=$WEB_IMAGE
    s=$(jq -c --arg n "$svc" '.services[] | select(.serviceName == $n)' <<<"$desc")
    primary=$(jq -c '.deployments[] | select(.status == "PRIMARY")' <<<"$s")
    state=$(jq -r '.rolloutState' <<<"$primary")
    td=$(jq -r '.taskDefinition' <<<"$primary")
    image=$(aws ecs describe-task-definition --task-definition "$td" --query 'taskDefinition.containerDefinitions[0].image' --output text)
    failed=$(jq '[.deployments[] | select(.rolloutState == "FAILED")] | length' <<<"$s")
    if [[ $state == FAILED || ($failed != 0 && $image != "$want") ]]; then
      echo "::error::$svc: deployment failed and was rolled back: $(jq -r '.rolloutStateReason // ""' <<<"$primary")" >&2
      exit 1
    fi
    if [[ $image != "$want" || $state != COMPLETED ]]; then
      pending+=("$svc:$state")
    fi
  done
  if ((${#pending[@]} == 0)); then
    echo "all services run the new images: ${services[*]}"
    exit 0
  fi
  if ((SECONDS > deadline)); then
    echo "::error::not stable after ${timeout_min}m: ${pending[*]}" >&2
    exit 1
  fi
  echo "waiting: ${pending[*]}"
  sleep 20
done
