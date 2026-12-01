BINARY  := pin
VERSION := $(shell cat VERSION)
LDFLAGS := -ldflags "-X punchlist/cmd.Version=$(VERSION)"

.PHONY: build test vet check e2e bump install clean

build:
	go build $(LDFLAGS) -o $(BINARY) .

test:
	go test ./...

vet:
	go vet ./...

check: test vet

# several contributors against a real remote; `scripts/e2e_collab.py --github OWNER/REPO` adds pull requests
e2e:
	python3 scripts/e2e_collab.py

# prepare the release the changelog marks (unreleased); see scripts/bump.sh --help
bump:
	scripts/bump.sh

install:
	go install $(LDFLAGS) .

clean:
	rm -f $(BINARY)
