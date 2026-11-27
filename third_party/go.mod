// This file exists only to keep third_party/ out of the rplay Go module.
// chiaki-ng ships standalone Go scripts; without this boundary they count as
// rplay packages, so `go mod tidy` adds their dependencies to the root go.mod
// and `go vet ./...` / `go test ./...` try to build them. Nothing here is built.
module rplay/third_party
