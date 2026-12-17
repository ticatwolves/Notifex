#!/usr/bin/env bash
# Read-only checks before bootstrapping or deploying an account
# (docs/runbooks/phase-8b.md, step 1). Changes nothing.
#   AWS_PROFILE=<profile> deploy/8b/preflight.sh staging|prod
# Exit 1 on a failure; warnings are things to fix before real traffic.
# shellcheck disable=SC2015 # ok/warn/bad always succeed, so A && ok || bad is safe
source "$(dirname "$0")/lib.sh"
env=$(env_arg "${1:-}")

say "Tools"
need aws jq docker python3 git
ok "aws, jq, docker, python3, git"
# deploy/ci/wait-services.sh uses mapfile; macOS ships bash 3.2 (brew install bash).
((BASH_VERSINFO[0] >= 4)) && ok "bash $BASH_VERSION" || bad "bash $BASH_VERSION is too old: install bash 4+ (brew install bash) and put it first on PATH"
docker buildx version >/dev/null 2>&1 && ok "docker buildx" || bad "docker buildx is missing (needed for linux/arm64 images)"
tfv=$("$TF" version -json 2>/dev/null | jq -r .terraform_version) || tfv=""
if [[ -z $tfv ]]; then
  bad "terraform not found (make bin/terraform-1.17.2/terraform, or set TF)"
elif [[ $(printf '%s\n1.11.0\n' "$tfv" | sort -V | head -1) != 1.11.0 ]]; then
  bad "terraform $tfv is older than 1.11 (write-only secrets need 1.11+)"
else
  ok "terraform $tfv"
fi

say "Configuration (envs/$env)"
vars=$(env_vars "$env")
account=$(jq -r .account_id <<<"$vars")
ok "tfvars: account $account, domain $(jq -r .domain <<<"$vars"), stage $(jq -r '.stage // "alpha"' <<<"$vars")"
[[ -f $ROOT/deploy/terraform/envs/$env/backend.hcl ]] && ok "backend.hcl present" ||
  warn "envs/$env/backend.hcl is missing: bootstrap.sh writes it"

say "Account"
check_account "$account"
ok "credentials are for $account, region $REGION"
if aws iam get-account-summary >/dev/null 2>&1; then ok "IAM is readable"; else warn "cannot read IAM: the profile may lack the rights bootstrap needs"; fi

say "DNS"
for k in domain_zone_id route53_zone_id; do
  z=$(jq -r --arg k "$k" '.[$k] // empty' <<<"$vars")
  [[ -z $z ]] && { [[ $k == route53_zone_id ]] && warn "route53_zone_id is empty: SES DNS records must be published by hand"; continue; }
  if name=$(aws route53 get-hosted-zone --id "$z" --query HostedZone.Name --output text 2>/dev/null); then
    ok "$k $z is $name"
  else
    bad "$k $z is not a hosted zone this account can read"
  fi
done

say "Email (SES)"
if ses=$(aws sesv2 get-account --output json 2>/dev/null); then
  [[ $(jq -r .ProductionAccessEnabled <<<"$ses") == true ]] && ok "SES production access" ||
    warn "SES is in the sandbox: only verified addresses receive mail (request production access, runbook step 4)"
  [[ $(jq -r .SendingEnabled <<<"$ses") == true ]] && ok "SES sending enabled" || bad "SES sending is disabled for this account"
  ok "SES quota: $(jq -r '.SendQuota.Max24HourSend' <<<"$ses") per 24 h, $(jq -r '.SendQuota.MaxSendRate' <<<"$ses")/s"
else
  bad "cannot read the SES account"
fi

say "SMS (SNS)"
if sb=$(aws sns get-sms-sandbox-account-status --query IsInSandbox --output text 2>/dev/null); then
  [[ $sb == False ]] && ok "SNS SMS out of the sandbox" ||
    warn "SNS SMS is in the sandbox: only verified numbers receive SMS (runbook step 4)"
else
  warn "cannot read the SNS SMS sandbox status"
fi
limit=$(aws sns get-sms-attributes --attributes MonthlySpendLimit --query 'attributes.MonthlySpendLimit' --output text 2>/dev/null || echo "?")
ok "SNS SMS account spend limit: ${limit} USD/month (AWS default 1; Terraform sets the configured value below the quota)"

say "Fargate quotas"
# shellcheck disable=SC2016 # JMESPath literals, not shell
aws service-quotas list-service-quotas --service-code fargate \
  --query 'Quotas[?contains(QuotaName, `vCPU`)].[QuotaName, Value]' --output text 2>/dev/null |
  while IFS=$'\t' read -r name value; do ok "$name: $value"; done || warn "cannot read Fargate quotas"

say "Summary"
echo "  ${FAILURES:-0} failures, ${WARNINGS:-0} warnings"
[[ ${FAILURES:-0} == 0 ]]
