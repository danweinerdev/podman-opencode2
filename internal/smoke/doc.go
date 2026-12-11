// Package smoke holds the live smoke test for the sandbox image and the
// launcher's nested mode. It drives the real launcher against a real Podman
// and the image built from this repository, which is why the test itself sits
// behind the `smoke` build tag. This file keeps the package present for the
// untagged build, so `go vet ./...` and `go test ./...` see it.
package smoke
