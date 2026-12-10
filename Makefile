FLAGS = -tags with_utls,with_quic -trimpath -ldflags "-s -w"

.PHONY: all test

all:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(FLAGS) -o dist/aline-linux-amd64 .
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(FLAGS) -o dist/aline-linux-arm64 .

test:
	go test -tags with_utls,with_quic ./...
