.PHONY: check

check:
	@test -z "$$(gofmt -l .)" || { echo "gofmt needed on:"; gofmt -l .; exit 1; }
	go vet ./...
	go tool mygo vet
	go test -count=1 ./...
