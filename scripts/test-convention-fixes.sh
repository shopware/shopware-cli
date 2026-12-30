#!/usr/bin/env bash
set -euo pipefail

# Exercise all autofix rules together, including overlapping string fixes
# and punctuation removal via expandEnd.
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
fixture_dir="$repo_root/ast-grep/tests/fixes"
test_dir="$(mktemp -d)"
trap 'rm -rf "$test_dir"' EXIT

for input in "$fixture_dir/"*input.go.txt; do
	cp "$input" "$test_dir/commands.go"
	# Overlapping field and literal fixes may require another pass.
	for ((pass = 0; pass < 5; pass++)); do
		cp "$test_dir/commands.go" "$test_dir/previous.go.txt"
		ast-grep scan --config "$repo_root/sgconfig.yml" "$test_dir" --update-all
		if cmp -s "$test_dir/previous.go.txt" "$test_dir/commands.go"; then
			break
		fi
	done
	gofmt -w "$test_dir/commands.go"
	diff -u "${input%input.go.txt}expected.go.txt" "$test_dir/commands.go"

	# A fixed file must lint cleanly and remain identical after another fix pass.
	ast-grep scan --config "$repo_root/sgconfig.yml" "$test_dir"
	cp "$test_dir/commands.go" "$test_dir/first-pass.go.txt"
	ast-grep scan --config "$repo_root/sgconfig.yml" "$test_dir" --update-all
	cmp "$test_dir/first-pass.go.txt" "$test_dir/commands.go"
done
