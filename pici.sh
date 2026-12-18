#!/usr/bin/env bash
set -euo pipefail

EVENT_TYPE="$(pici data event)"

docker image inspect golangci-lint:local >/dev/null 2>&1 || docker build -q -t golangci-lint:local -f ./Dockerfile.golangci .
pici step lint -d -- docker run -t --rm -v "$(pwd):/app" -w /app golangci-lint:local golangci-lint run
pici step build -d -- docker build -t pico-test -f ./Dockerfile.test .
pici wait
pici step test -- docker run -t --rm -v /var/run/docker.sock:/var/run/docker.sock -e REQUIRE_TESTCONTAINERS=1 pico-test

if [ "$EVENT_TYPE" != "git.tag" ]; then
  exit 0
fi

DOCKER_TAG="latest"
DOCKER_PLATFORM="linux/amd64,linux/arm64"

docker buildx ls | grep pico || docker buildx create --name pico
docker buildx use pico
pici step caddy -d -- docker buildx build --push --platform "$DOCKER_PLATFORM" -t "ghcr.io/picosh/pico/caddy:$DOCKER_TAG" ./caddy
pici step bouncer -- docker buildx build --push --platform "$DOCKER_PLATFORM" -t "ghcr.io/picosh/pico/bouncer:$DOCKER_TAG" -f bouncer/Dockerfile .
pici wait

pici step pico-ssh -- docker buildx build --push --platform "$DOCKER_PLATFORM" -t "ghcr.io/picosh/pico/pico-ssh:$DOCKER_TAG" --build-arg APP=pico --target release-ssh .
pici step auth -- docker buildx build --push --platform "$DOCKER_PLATFORM" -t "ghcr.io/picosh/pico/auth-web:$DOCKER_TAG" --build-arg APP=auth --target release-web .
pici step cdn -- docker buildx build --push --platform "$DOCKER_PLATFORM" -t "ghcr.io/picosh/pico/pgs-cdn:$DOCKER_TAG" --target release-web -f Dockerfile.cdn .
pici step standalone -- docker buildx build --push --platform "$DOCKER_PLATFORM" -t "ghcr.io/picosh/pgs:$DOCKER_TAG" --target release -f Dockerfile.standalone .
pici wait

apps=("prose" "pastes" "pgs" "feeds" "pipe")
for APP in "${apps[@]}"; do
  pici step "$APP-ssh" -d -- docker buildx build --push --platform "$DOCKER_PLATFORM" -t "ghcr.io/picosh/pico/$APP-ssh:$DOCKER_TAG" --build-arg "APP=$APP" --target release-ssh .
  pici step "$APP-web" -d -- docker buildx build --push --platform "$DOCKER_PLATFORM" -t "ghcr.io/picosh/pico/$APP-web:$DOCKER_TAG" --build-arg "APP=$APP" --target release-web .
  pici wait
done
