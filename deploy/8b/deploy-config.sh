#!/usr/bin/env bash
# Prints the DEPLOY_CONFIG repository variable (docs/runbooks/deploy.md) from
# the bootstrap outputs and envs/<env> tfvars of each bootstrapped account
# (docs/runbooks/phase-8b.md, step 7). Reads local files only; needs no
# AWS credentials. Nothing in it is secret.
#   deploy/8b/deploy-config.sh > deploy/8b/out/deploy-config.json
source "$(dirname "$0")/lib.sh"
need jq
dir=$ROOT/deploy/terraform/bootstrap
config='{}'
for env in staging prod; do
  if [[ ! -f $dir/terraform.tfstate.d/$env/terraform.tfstate ]]; then
    echo "skipping $env: not bootstrapped from this checkout" >&2
    continue
  fi
  outputs=$(TF_WORKSPACE=$env "$TF" -chdir="$dir" output -json)
  vars=$(env_vars "$env" | jq -c 'del(.core_image, .web_image)')
  config=$(jq -c --arg env "$env" --argjson o "$outputs" --argjson v "$vars" '
    .[$env] = {
      apply_role_arn: $o.apply_role_arn.value,
      plan_role_arn: $o.plan_role_arn.value,
      state_bucket: $o.state_bucket.value,
      tfvars: $v
    }' <<<"$config")
done
[[ $config != '{}' ]] || die "no account is bootstrapped yet (deploy/8b/bootstrap.sh)"
jq . <<<"$config"
