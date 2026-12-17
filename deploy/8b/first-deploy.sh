#!/usr/bin/env bash
# First deploy of an environment, by hand (docs/runbooks/phase-8b.md, step 5).
# The deploy workflow assumes the stack exists, so the first one runs here,
# with the account's apply role or an administrator:
#   AWS_PROFILE=<profile> deploy/8b/first-deploy.sh staging|prod
#
#   1. create the image repositories alone (targeted apply);
#   2. build the core and console images for linux/arm64 from this checkout,
#      scan them with Trivy (CRITICAL/HIGH fail) and push them;
#   3. apply everything with those image digests;
#   4. run `migrate up` as a one-off ECS task (it also creates the database
#      logins, so services can't connect before this);
#   5. restart the services and wait until all run the new images.
# Every apply shows its plan and asks first. Safe to re-run: a re-run reuses
# what exists and pushes new image tags.
source "$(dirname "$0")/lib.sh"
env=$(env_arg "${1:-}")
need aws jq docker git
((BASH_VERSINFO[0] >= 4)) || die "needs bash 4+ (deploy/ci/wait-services.sh uses mapfile): brew install bash"
tfdir=$ROOT/deploy/terraform/envs/$env
[[ -f $tfdir/backend.hcl ]] || die "envs/$env/backend.hcl is missing: run deploy/8b/bootstrap.sh $env first"
vars=$(env_vars "$env")
account=$(jq -r .account_id <<<"$vars")
check_account "$account"
registry=$account.dkr.ecr.$REGION.amazonaws.com

if [[ -n $(git -C "$ROOT" status --porcelain --untracked-files=no) ]]; then
  echo "note: the working tree has uncommitted changes; the images are built from it as it is"
fi
tag=manual-$(git -C "$ROOT" rev-parse --short=12 HEAD)-$(date -u +%Y%m%dT%H%M%SZ)

say "Terraform init (state in $(sed -nE 's/^bucket *= *"(.*)"/\1/p' "$tfdir/backend.hcl"))"
"$TF" -chdir="$tfdir" init -input=false -backend-config=backend.hcl

say "1. Image repositories"
zero=sha256:$(printf '0%.0s' {1..64})
"$TF" -chdir="$tfdir" plan -input=false -target=module.foundation.module.ecr \
  -var "core_image=$registry/notifex-$env/core@$zero" -var "web_image=$registry/notifex-$env/web@$zero" \
  -out="$OUT/$env-ecr.tfplan"
confirm "Create the image repositories in $account?"
"$TF" -chdir="$tfdir" apply -input=false "$OUT/$env-ecr.tfplan"

say "2. Build, scan and push images (tag $tag)"
aws ecr get-login-password | docker login --username AWS --password-stdin "$registry" >/dev/null
build() { # build <name> <context> <dockerfile> [build-arg]; prints repo@digest, logs to stderr
  local name=$1 ctx=$2 file=$3 local_ref=notifex-8b/$1:$tag
  docker buildx build --platform linux/arm64 --provenance=false --load -t "$local_ref" -f "$ROOT/$file" ${4:+--build-arg "$4"} "$ROOT/$ctx" >&2
  docker save -o "$OUT/$name.tar" "$local_ref"
  docker run --rm -v "$OUT:/in:ro" "$TRIVY_IMAGE" image --quiet --input "/in/$name.tar" \
    --severity CRITICAL,HIGH --ignore-unfixed --exit-code 1 >&2 || die "$name image has CRITICAL/HIGH findings"
  docker tag "$local_ref" "$registry/notifex-$env/$name:$tag"
  docker push --quiet "$registry/notifex-$env/$name:$tag" >/dev/null
  rm -f "$OUT/$name.tar"
  local digest
  digest=$(aws ecr describe-images --repository-name "notifex-$env/$name" --image-ids "imageTag=$tag" \
    --query 'imageDetails[0].imageDigest' --output text)
  echo "$registry/notifex-$env/$name@$digest"
}
core=$(build core . deploy/docker/core.Dockerfile "VERSION=$tag" | tail -1)
web=$(build web web deploy/docker/web.Dockerfile | tail -1)
ok "core $core"
ok "web  $web"
printf 'CORE_IMAGE=%s\nWEB_IMAGE=%s\n' "$core" "$web" >"$OUT/$env-images.env"

say "3. Apply everything"
"$TF" -chdir="$tfdir" plan -input=false -var "core_image=$core" -var "web_image=$web" -out="$OUT/$env-all.tfplan"
echo "Services start now and fail their health checks until step 4 has created the database logins; that is expected."
confirm "Apply this plan to $account?"
"$TF" -chdir="$tfdir" apply -input=false "$OUT/$env-all.tfplan"
"$TF" -chdir="$tfdir" output -json deploy >"$OUT/$env-deploy.json"
"$TF" -chdir="$tfdir" output -json operator_access >"$OUT/$env-operator-access.json"

say "4. Migrate"
"$ROOT/deploy/ci/run-migrate.sh" "$OUT/$env-deploy.json" "notifex-$env-migrate" "$core"

say "5. Restart services and wait"
cluster=$(jq -re .cluster "$OUT/$env-deploy.json")
for s in $(jq -r '.services[]' "$OUT/$env-deploy.json"); do
  aws ecs update-service --cluster "$cluster" --service "$s" --force-new-deployment --query service.serviceName --output text >/dev/null
  ok "restarted $s"
done
CORE_IMAGE=$core WEB_IMAGE=$web "$ROOT/deploy/ci/wait-services.sh" "$OUT/$env-deploy.json"

say "Done"
echo "Next (runbook step 6): subscribe on-call to the alert topics, then create the smoke tenant:"
"$TF" -chdir="$tfdir" output -json alert_topics
