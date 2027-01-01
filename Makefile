# Everything the check job in .github/workflows/ci.yml runs.
.PHONY: check
check:
	test -z "$$(gofmt -l . | tee /dev/stderr)"
	go vet ./...
	go test -race ./...
	npm --prefix web ci
	npm --prefix web test
	npm --prefix web run build
	npm --prefix web run test:browser
