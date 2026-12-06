.PHONY: build test lint run clean

build:
	go build -o bin/dockhand .

test:
	go test -race ./...

lint:
	go vet ./...
	golangci-lint run

run: build
	./bin/dockhand $(ARGS)

clean:
	rm -rf bin
