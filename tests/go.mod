// Test sources are compiled in their production packages by tools/test.
// This module boundary keeps root go-list discovery from compiling fixtures
// as separate packages. Use: go run ./tools/test
module github.com/ispengya/peerfold/tests

go 1.27.0
