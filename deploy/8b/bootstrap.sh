#!/usr/bin/env bash
# Applies deploy/terraform/bootstrap to one account (docs/runbooks/phase-8b.md,
# step 2): the state bucket, the GitHub OIDC plan and apply roles, budgets.
# Run once per account, with administrator credentials for that account.
#   AWS_PROFILE=<admin profile> deploy/8b/bootstrap.sh staging|prod
# Inputs: deploy/terraform/bootstrap/<env>.tfvars (copy terraform.tfvars.example;
# gitignored). State is local, one workspace per account, then copied into
# the new state bucket so it isn't lost with this laptop.
source "$(dirname "$0")/lib.sh"
env=$(env_arg "${1:-}")
need aws jq
dir=$ROOT/deploy/terraform/bootstrap
varfile=$dir/$env.tfvars
[[ -f $varfile ]] || die "write $varfile first (from terraform.tfvars.example, with env = \"$env\")"
grep -q '<' "$varfile" && die "$varfile still has <placeholders>"
grep -Eq "^[[:space:]]*env[[:space:]]*=[[:space:]]*\"$env\"" "$varfile" || die "$varfile must set env = \"$env\""
account=$(sed -nE 's/^[[:space:]]*account_id[[:space:]]*=[[:space:]]*"([0-9]{12})".*/\1/p' "$varfile")
[[ -n $account ]] || die "$varfile must set account_id to a 12-digit account id"
check_account "$account"

say "Plan (account $account, workspace $env)"
"$TF" -chdir="$dir" init -input=false
"$TF" -chdir="$dir" workspace select -or-create "$env"
"$TF" -chdir="$dir" plan -input=false -var-file="$env.tfvars" -out="$OUT/bootstrap-$env.tfplan"
confirm "Apply this plan to account $account?"
"$TF" -chdir="$dir" apply -input=false "$OUT/bootstrap-$env.tfplan"

outputs=$("$TF" -chdir="$dir" output -json)
bucket=$(jq -re .state_bucket.value <<<"$outputs")
printf 'bucket = "%s"\nregion = "%s"\n' "$bucket" "$REGION" >"$ROOT/deploy/terraform/envs/$env/backend.hcl"
ok "wrote deploy/terraform/envs/$env/backend.hcl"

say "Backing up the bootstrap state into $bucket"
state=$dir/terraform.tfstate.d/$env/terraform.tfstate
aws s3 cp "$state" "s3://$bucket/bootstrap/$env/terraform.tfstate" --only-show-errors
ok "s3://$bucket/bootstrap/$env/terraform.tfstate (restore it here before changing bootstrap again)"

say "Outputs for DEPLOY_CONFIG (deploy/8b/deploy-config.sh reads them)"
jq '{state_bucket: .state_bucket.value, plan_role_arn: .plan_role_arn.value, apply_role_arn: .apply_role_arn.value}' <<<"$outputs"
