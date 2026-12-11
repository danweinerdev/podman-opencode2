// Package imagecontract holds the image-contract tests. They assert the built
// image's shape from the two inputs that define it, the Containerfile and the
// baked OpenCode config, and fail when the image files disagree with
// internal/policy. Nothing here ships in the launcher binary.
package imagecontract
