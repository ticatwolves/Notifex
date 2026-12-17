#!/usr/bin/env bash
# Point-in-time restore drill (docs/runbooks/drills.md; phase-8b.md step 10).
# Restores the environment's database to a new instance, times it, and
# leaves it for the checks in drills.md; --cleanup deletes it afterwards.
# The source instance is never touched.
#   AWS_PROFILE=<profile> deploy/8b/drill-restore.sh staging|prod [--cleanup]
#   RESTORE_TIME=<UTC, e.g. 2027-01-10T09:00:00Z> (default: 5 minutes ago)
source "$(dirname "$0")/lib.sh"
env=$(env_arg "${1:-}")
need aws jq
check_account "$(env_vars "$env" | jq -r .account_id)"
src=notifex-$env
copy=notifex-$env-restore-drill

if [[ ${2:-} == --cleanup ]]; then
  confirm "Delete $copy (no final snapshot; it is not managed by Terraform)?"
  aws rds delete-db-instance --db-instance-identifier "$copy" --skip-final-snapshot --query DBInstance.DBInstanceStatus --output text
  aws rds wait db-instance-deleted --db-instance-identifier "$copy"
  ok "deleted $copy"
  exit 0
fi

info=$(aws rds describe-db-instances --db-instance-identifier "$src" --output json | jq '.DBInstances[0]')
subnets=$(jq -r .DBSubnetGroup.DBSubnetGroupName <<<"$info")
sgs=$(jq -r '[.VpcSecurityGroups[].VpcSecurityGroupId] | join(" ")' <<<"$info")
latest=$(jq -r .LatestRestorableTime <<<"$info")
when=${RESTORE_TIME:-$(date -u -v-5M +%FT%TZ 2>/dev/null || date -u -d '-5 min' +%FT%TZ)}
echo "Restore $src as of $when (latest restorable: $latest) into $copy, subnet group $subnets, security groups $sgs."
echo "It runs until --cleanup deletes it, at the instance's hourly price."
confirm "Start the restore?"

log=$OUT/$env-restore-$(date -u +%Y%m%dT%H%M%SZ).txt
t0=$(date +%s)
# shellcheck disable=SC2086 # sgs is a space-separated list
aws rds restore-db-instance-to-point-in-time --source-db-instance-identifier "$src" \
  --target-db-instance-identifier "$copy" --restore-time "$when" \
  --db-subnet-group-name "$subnets" --vpc-security-group-ids $sgs \
  --no-publicly-accessible --no-multi-az --query DBInstance.DBInstanceStatus --output text
aws rds wait db-instance-available --db-instance-identifier "$copy"
secs=$(($(date +%s) - t0))
endpoint=$(aws rds describe-db-instances --db-instance-identifier "$copy" --query 'DBInstances[0].Endpoint.Address' --output text)
{
  echo "restore point (RPO reference): $when"
  echo "restore duration (RTO floor): $secs s"
  echo "endpoint: $endpoint"
} | tee "$log"
echo "Next: the checks in docs/runbooks/drills.md (Staging: point-in-time restore, steps 2-3), then: $(basename "$0") $env --cleanup"
