FLAGS = -tags with_utls -trimpath -ldflags "-s -w"

.PHONY: all test

all:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(FLAGS) -o dist/aqiao-linux-amd64 .
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(FLAGS) -o dist/aqiao-linux-arm64 .

test:
	go test -tags with_utls ./...
