#!/bin/sh
# Exercises scripts/check-errorf-percent-s.sh in a temporary git repository.
set -eu

root=$(cd -- "$(dirname "$0")/.." && pwd)
script=$root/scripts/check-errorf-percent-s.sh

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

ok() {
	echo "ok: $*"
}

mkdir -p "$tmp/scripts"
cp "$script" "$tmp/scripts/check-errorf-percent-s.sh"

cd "$tmp"
git init -q
git config user.name test
git config user.email test@example.com

cat > base.go <<'EOF'
package p

import "fmt"

func preExisting(s string) error {
	return fmt.Errorf("%s", s)
}
EOF
git add base.go
git commit -q -m "base"
base=$(git rev-parse HEAD)

BASE_SHA="$base" sh scripts/check-errorf-percent-s.sh || fail "pre-existing call should pass"
ok "pre-existing call is ignored"

cat > bad.go <<'EOF'
package p

import "fmt"

func bad(s string) error {
	return fmt.Errorf("%s", s)
}
EOF
if BASE_SHA="$base" sh scripts/check-errorf-percent-s.sh 2>/dev/null; then
	fail "untracked fmt.Errorf(\"%s\", s) should fail"
fi
ok "untracked double-quoted %s fails"

git add bad.go
if BASE_SHA="$base" sh scripts/check-errorf-percent-s.sh 2>/dev/null; then
	fail "tracked fmt.Errorf(\"%s\", s) should fail"
fi
ok "tracked double-quoted %s fails"

cat > bad.go <<'EOF'
package p

import "fmt"

func badRaw(s string) error {
	return fmt.Errorf(`%s`, s)
}
EOF
if BASE_SHA="$base" sh scripts/check-errorf-percent-s.sh 2>/dev/null; then
	fail "raw-string fmt.Errorf(\`%s\`, s) should fail"
fi
ok "raw-string %s fails"

cat > bad.go <<'EOF'
package p

import (
	"errors"
	"fmt"
)

// fmt.Errorf("%s", s) in a comment is allowed.
func good(a, b string) error {
	if a != "" {
		return fmt.Errorf("%s: %s", a, b) // fmt.Errorf("%s", a)
	}
	return errors.New(b)
}
EOF
BASE_SHA="$base" sh scripts/check-errorf-percent-s.sh || fail "errors.New, multi-part format, and comments should pass"
ok "errors.New, multi-part format, and comments pass"

echo "check-errorf-percent-s tests passed"
