#!/bin/sh
# Sourced only in the --self-test subshell. Uses real git repositories and a
# stand-in for brew --repository.
work=$tmp/tap-work
evidence=$tmp/test.log
version=2.0.0
mkdir -p "$work" || exit 1
brew() {
	[ "$*" = "--repository lu-zhengda/tap" ] || return 1
	printf '%s\n' "$clone"
}
fixture_git() { git -c user.name=test -c user.email=test@example.invalid -c commit.gpgsign=false "$@"; }
publish() {
	mkdir -p "$1/Casks" || return 1
	printf 'cask "updater" do\n  version "%s"\nend\n' "$2" >"$1/Casks/updater.rb" &&
		fixture_git -C "$1" add Casks && fixture_git -C "$1" commit -qm "$2"
}
cask() { sed -n 's/^  version "\(.*\)"$/\1/p' "$clone/Casks/updater.rb"; }
origin=$tmp/tap-origin
git init -q "$origin" && mkdir "$origin/Casks" && printf 'old\n' >"$origin/Casks/old" &&
	publish "$origin" 1.0.0 || exit 1
for name in behind offline local-work branch deleted ignored password slow during; do
	git clone -q "$origin" "$tmp/tap-$name" || exit 1
done

# The release has not reached the tap's origin yet.
clone=$tmp/tap-behind
if refresh_tap 2>"$work/log"; then exit 1; fi
grep -q "tap is behind the release" "$work/log" || exit 1

publish "$origin" 2.0.0 || exit 1
refresh_tap 2>"$work/log" || exit 1
[ "$(cask)" = 2.0.0 ] || exit 1

# An unreachable origin fails an old tap and accepts a current one.
git -C "$clone" remote set-url origin "$tmp/missing" || exit 1
refresh_tap 2>"$work/log" || exit 1
clone=$tmp/tap-offline
git -C "$clone" remote set-url origin "$tmp/missing" || exit 1
if refresh_tap 2>"$work/log"; then exit 1; fi
grep -q "tap is behind the release" "$work/log" || exit 1
[ "$(cask)" = 1.0.0 ] || exit 1

# Local commits stop the fast-forward and stay in place.
clone=$tmp/tap-local-work
publish "$clone" 1.5.0 || exit 1
head=$(git -C "$clone" rev-parse HEAD)
if refresh_tap 2>"$work/log"; then exit 1; fi
[ "$(git -C "$clone" rev-parse HEAD)" = "$head" ] || exit 1

clone=$tmp/not-tapped
if refresh_tap 2>"$work/log"; then exit 1; fi
grep -q "not checked out" "$work/log" || exit 1

# Nothing local is lost: another branch, a deleted file, an ignored file.
stale() {
	before=$(git -C "$clone" rev-parse HEAD; git -C "$clone" status --porcelain --ignored)
	if refresh_tap 2>"$work/log"; then return 1; fi
	grep -q "tap is behind the release" "$work/log" &&
		[ "$(git -C "$clone" rev-parse HEAD; git -C "$clone" status --porcelain --ignored)" = "$before" ]
}
printf 'upstream\n' >"$origin/notes" && printf 'changed\n' >"$origin/Casks/old" || exit 1
git -C "$origin" add notes Casks && fixture_git -C "$origin" commit -qm notes || exit 1

clone=$tmp/tap-branch
git -C "$clone" checkout -q -b mine --track "$(git -C "$clone" symbolic-ref --short refs/remotes/origin/HEAD)" || exit 1
stale && grep -q "not on the default branch" "$work/log" || exit 1

clone=$tmp/tap-deleted
printf 'kept\n' >"$clone/scratch" && stale && grep -q "has local changes" "$work/log" || exit 1
rm "$clone/scratch" && git -C "$clone" rm -q --cached Casks/updater.rb && stale || exit 1

clone=$tmp/tap-ignored
printf 'notes\n' >>"$clone/.git/info/exclude" && printf 'mine\n' >"$clone/notes" || exit 1
stale && [ "$(cat "$clone/notes")" = mine ] || exit 1

# Work that starts while the fetch runs is found too.
clone=$tmp/tap-during
git -C "$clone" config remote.origin.uploadpack "rm '$clone/Casks/old'; git-upload-pack"
if refresh_tap 2>"$work/log"; then exit 1; fi
grep -q "git fetch exit=0" "$work/log" && grep -q "has local changes" "$work/log" || exit 1
[ ! -e "$clone/Casks/old" ] && [ "$(cask)" = 1.0.0 ] || exit 1

# A fetch that asks for a password fails without asking.
clone=$tmp/tap-password
cat >"$tmp/askpass" <<ASKPASS
#!/bin/sh
echo asked >>"$tmp/asked"
ASKPASS
chmod +x "$tmp/askpass"
cat >"$tmp/server.py" <<'SERVER'
import http.server, sys
class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        open(sys.argv[2], "a").write("401\n")
        self.send_response(401)
        self.send_header("WWW-Authenticate", "Basic realm=test")
        self.send_header("Content-Length", "0")
        self.end_headers()
    def log_message(self, *args):
        pass
server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
print(server.server_port, file=open(sys.argv[1] + ".new", "w"), flush=True)
import os
os.rename(sys.argv[1] + ".new", sys.argv[1])
server.serve_forever()
SERVER
python3 "$tmp/server.py" "$tmp/port" "$tmp/served" &
server=$!
trap 'kill "$server" 2>/dev/null' EXIT
i=0
while [ ! -f "$tmp/port" ] && [ "$i" -lt 100 ]; do sleep 0.1; i=$((i + 1)); done
[ -s "$tmp/port" ] || exit 1
git -C "$clone" remote set-url origin "http://127.0.0.1:$(cat "$tmp/port")/tap.git" || exit 1
git -C "$clone" config core.askPass "$tmp/askpass"
git -C "$clone" config credential.helper "!$tmp/askpass"
( GIT_ASKPASS=$tmp/askpass; SSH_ASKPASS=$tmp/askpass; export GIT_ASKPASS SSH_ASKPASS; stale ) || exit 1
grep -q "git fetch exit=128" "$work/log" && [ -s "$tmp/served" ] && [ ! -e "$tmp/asked" ] || exit 1

# A fetch over the limit ends, and so does the helper it started.
clone=$tmp/tap-slow
git -C "$clone" config remote.origin.uploadpack "echo \$\$ >'$tmp/helper'; sleep 30; :"
( TAP_FETCH_LIMIT=5; stale ) && grep -q "git fetch stopped" "$work/log" || exit 1
helper=$(cat "$tmp/helper") || exit 1
i=0
while kill -0 "$helper" 2>/dev/null; do
	[ "$i" -lt 50 ] || exit 1
	sleep 0.1
	i=$((i + 1))
done

# The real run stops at a stale tap, before it downloads or installs anything.
stopped=0
(
	VERIFY_UPDATER_EVIDENCE_DIR=$tmp/evidence
	TMPDIR=$tmp
	snapshot_pids() { :; }
	list_helper_dirs() { :; }
	list_self_stages() { :; }
	require_tools() { :; }
	snapshot_inventory() { :; }
	resolve_version() { :; }
	check_release_published() { :; }
	refresh_tap() { return 1; }
	check_release_assets() { : >"$tmp/went-on"; exit 0; }
	cleanup() { :; }
	finish() { [ "$fail" = 1 ] && exit 7; exit 0; }
	main
) 2>"$work/log" || stopped=$?
[ "$stopped" = 7 ] && grep -q "FAIL brew-tap" "$work/log" && [ ! -e "$tmp/went-on" ] || exit 1
