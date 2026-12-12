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

build:
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -o dist/lan-steward .

demo:
	go run . demo
