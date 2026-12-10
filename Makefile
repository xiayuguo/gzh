BINARY := gzh
VERSION ?= 0.1.0
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build test clean install

build:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/gzh

test:
	go test -v -race ./...

install:
	go install -ldflags "$(LDFLAGS)" ./cmd/gzh

clean:
	rm -f $(BINARY) $(BINARY).exe
	rm -rf dist/
