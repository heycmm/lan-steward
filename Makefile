.PHONY: check build demo
check:
	go test ./...
	go vet ./...
	sh -n deploy/install.sh
	sh -n deploy/wait-ready
	sh -n deploy/docker/entrypoint
	sh -n deploy/docker/start.sh
	sh -n deploy/docker/prepare-publisher.sh
	sh -n tests/gateway.sh
	sh -n tests/quota-lab.sh
	sh -n tests/inspection.sh
	sh -n tests/inspection-lab.sh
	sh -n tests/standalone.sh
	sh -n tests/standalone-config.sh
	sh -n tests/standalone-lab.sh
	sh -n tests/vpn.sh
	sh -n tests/vpn-lab.sh
	sh -n tests/lan-access.sh
	sh -n tests/lan-access-lab.sh

build:
	@rev=; if test -e .git && changes=$$(git status --porcelain) && test -z "$$changes"; then rev=$$(git rev-parse --verify HEAD); fi; \
	CGO_ENABLED=1 go build -tags netgo,osusergo -trimpath -buildvcs=false -ldflags="$${rev:+-X main.buildRevision=$$rev}" -o dist/lan-steward .

demo:
	go run . demo
