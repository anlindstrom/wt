#!/usr/bin/env bash
# Run every example `wt <command> --help` prints, verbatim, against throwaway
# repositories — one per example, so nothing depends on what ran before it.
#
#   make build && scripts/verify-help-examples.sh
#
# The examples are read back out of the built binary, so this cannot drift
# from what help actually says. It ends by naming any printed example it did
# not run, and exits non-zero if one failed or was not run: CI runs it, so a
# new example that is not listed here fails the build. The two lines naming
# a path that cannot be used here, the hook's placeholder and the session
# reply socket under /tmp/cc-socks, are run with a real path substituted.
# The session inboxes are sockets python3 listens on.
#
# Not part of `make check`: it builds a few dozen git repositories and takes
# about a minute.
set -u
SRC=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
WT=$SRC/bin/wt
if [ ! -x "$WT" ]; then echo "build it first: make build" >&2; exit 2; fi
BASE=${TMPDIR:-/tmp}/wt-ex.$$
mkdir -p "$BASE"
export PATH="$SRC/bin:$PATH"
n=0; pass=0; fail=0
FAILED=(); RAN=()

# make_repo is the bats fixture's, so the examples run against the repository
# the tests use. WT_TEST_TMPDIR is where it puts the user settings it keeps
# away from the developer's own.
export WT_TEST_TMPDIR=$BASE
source "$SRC/test/helpers.bash"

make_plain() {
    local d=$1/myrepo
    make_repo "$d"
    echo hello > "$d/README.md"
    printf 'test:\n\t@true\n' > "$d/Makefile"
    git -C "$d" add -A; git -C "$d" commit -qm init
    git -C "$d" branch release-2.1
    git -C "$d" tag v2.1
    git -C "$d" remote add origin "$d"; git -C "$d" fetch -q origin
    echo "$d"
}
# The same repository before it has a worktree.conf, for wt init.
make_noconf() {
    local d=$1/myrepo
    make_repo "$d"
    rm -r "$d/bin"
    echo hello > "$d/README.md"
    git -C "$d" add -A; git -C "$d" commit -qm init
    echo "$d"
}
make_worktrees() {
    local d; d=$(make_plain "$1")
    (cd "$d" && "$WT" new fix/login-crash --no-setup >/dev/null 2>&1)
    (cd "$d" && "$WT" new feat/api-tidy --no-setup >/dev/null 2>&1)
    git -C "$d" worktree add -q -b feat_wt/spare "$1/myrepo-login-crash"
    git -C "$d" worktree add -q -b chore_wt/old "$1/myrepo-old"
    echo dirt > "$1/myrepo_wt/feat_wt/api-tidy/dirt.txt"
    git -C "$1/myrepo_wt/feat_wt/api-tidy" add -A
    echo "$d"
}
make_sync() {
    local d; d=$(make_plain "$1")
    printf 'conflicts:\n  - paths: [v.txt]\n    strategy: owned-line\n    line: %s\n    rule: max-plus-patch\n' "'^\\d'" > "$d/.wt-sync.yaml"
    printf '1.0.0\n' > "$d/v.txt"
    git -C "$d" add -A; git -C "$d" -c commit.gpgsign=false commit -qm declare
    local w
    for w in fix/login-crash feat/api-tidy; do (cd "$d" && "$WT" new "$w" --no-setup >/dev/null 2>&1); done
    printf '1.0.1\n' > "$1/myrepo_wt/fix_wt/login-crash/v.txt"
    git -C "$1/myrepo_wt/fix_wt/login-crash" -c commit.gpgsign=false -c user.email=t@e.com -c user.name=T commit -qam bump
    printf '1.0.2\n' > "$1/myrepo_wt/feat_wt/api-tidy/v.txt"
    git -C "$1/myrepo_wt/feat_wt/api-tidy" -c commit.gpgsign=false -c user.email=t@e.com -c user.name=T commit -qam bump
    printf '1.0.5\n' > "$d/v.txt"
    git -C "$d" -c commit.gpgsign=false commit -qam "trunk bump"
    git -C "$d" fetch -q origin
    echo "$d"
}
# make_sync, plus a file nothing in the declaration claims that moved on both
# sides: the run resolves v.txt, stops on a.txt and hands the worktree over.
# The resolution is already staged, so `wt sync resume` has something to
# continue.
make_resume() {
    local d w; d=$(make_sync "$1"); w=$1/myrepo_wt/fix_wt/login-crash
    printf 'branch\n' > "$w/a.txt"
    git -C "$w" add -A
    git -C "$w" -c commit.gpgsign=false -c user.email=t@e.com -c user.name=T commit -qm "a on the branch"
    printf 'trunk\n' > "$d/a.txt"
    git -C "$d" add -A; git -C "$d" -c commit.gpgsign=false commit -qm "a on trunk"
    git -C "$d" fetch -q origin
    (cd "$d" && "$WT" sync rebase login-crash --yes >/dev/null 2>&1)
    printf 'resolved\n' > "$w/a.txt"
    git -C "$w" add -- a.txt
    echo "$d"
}
# make_worktrees, plus a plain branch trunk already contains, so a sweep has
# a branch to delete, clean merged worktrees to remove (login-crash, spare and
# old are cut from trunk and never committed to) and a dirty merged worktree
# (api-tidy, with dirt staged) to keep and say why.
# make_sync under a root named work, make_plain under one named oss, and a
# profile api naming the first: what --all, --roots and --profile select. The
# roots are this case's own settings, like every other case's.
make_fleet() {
    local d; d=$(make_sync "$1/work")
    make_plain "$1/oss" >/dev/null
    "$WT" config set root.work "$1/work" >/dev/null
    "$WT" config set root.oss "$1/oss" >/dev/null
    "$WT" config set profile.api "$d" >/dev/null
    echo "$d"
}
# make_worktrees with login-crash already moved aside into ../trash/lc, for
# wt restore and wt purge.
make_moved() {
    local d; d=$(make_worktrees "$1")
    mkdir -p "$1/trash"
    (cd "$d" && "$WT" remove login-crash --yes --move-to "$1/trash/lc" >/dev/null 2>&1)
    echo "$d"
}
# make_plain with a bare origin of its own and backups for wt refs: backup/x
# and the annotated tag safe-1 on trunk's parent, so trunk contains both, and
# the same pushed to origin.
make_refs() {
    local d; d=$(make_plain "$1")
    git -C "$d" commit -q --allow-empty -m second
    git -C "$d" branch backup/x HEAD~1
    git -C "$d" tag -a -m safety safe-1 HEAD~1
    git clone -q --bare "$d" "$1/origin.git"
    git -C "$d" remote set-url origin "$1/origin.git"
    git -C "$d" fetch -q origin
    git -C "$d" remote set-head origin main
    echo "$d"
}
# make_refs swept once, as the run the restore and purge examples name.
make_refsrun() {
    local d; d=$(make_refs "$1")
    (cd "$d" && "$WT" refs sweep --yes --no-fetch --run-id 20260930T091500Z-3f2a >/dev/null 2>&1)
    echo "$d"
}
make_sweep() {
    local d; d=$(make_worktrees "$1")
    git -C "$d" branch done-work
    echo "$d"
}
# make_sync, plus a bin of its own first on the PATH and a home of its own,
# so the keep examples touch nothing of this machine's: a claude that lists
# no sessions (a pass refuses to run without one to ask, and CI has none; a
# real one must not be asked either), and a launchctl that writes and
# removes a plist without reaching launchd. Off macOS, start and stop are
# not run at all: they exit 2 there by design, so check lists them as
# skipped and counts them as covered.
make_keep() {
    local d; d=$(make_sync "$1")
    keep_bin "$1"
    echo "$d"
}
# make_fleet with make_keep's bin and home: the keep examples across
# repositories.
make_keepfleet() {
    local d; d=$(make_fleet "$1")
    keep_bin "$1"
    echo "$d"
}
keep_bin() {
    mkdir -p "$1/home" "$1/bin"
    printf '#!/bin/sh\n[ "$1" = agents ] && echo "[]"\nexit 0\n' > "$1/bin/claude"
    # It remembers which jobs were bootstrapped, so print answers as launchd
    # would.
    printf '#!/bin/sh\necho "$@" >> "%s/launchctl.calls"\ncase "$1" in\n  bootstrap) touch "%s/loaded.$(basename "$3" .plist)" ;;\n  bootout) rm -f "%s/loaded.${2##*/}" ;;\n  print) [ -e "%s/loaded.${2##*/}" ] || exit 1 ;;\nesac\nexit 0\n' "$1" "$1" "$1" "$1" > "$1/bin/launchctl"
    chmod +x "$1/bin/claude" "$1/bin/launchctl"
}

# make_worktrees, plus a claude first on the PATH that lists two background
# sessions in the login-crash worktree, so wt attach has something to find.
# It starts nothing, whatever it is asked: nothing here reaches a real claude.
# The roots are the case's own directory, so a session id is looked for as a
# worktree there and not under the developer's roots.
make_sessions() {
    local d; d=$(make_worktrees "$1")
    # claude reports a directory with its symlinks resolved, as git does.
    local there; there=$(cd "$1/myrepo_wt/fix_wt/login-crash" && pwd -P)
    mkdir -p "$1/bin"
    cat > "$1/bin/claude" <<CLAUDE
#!/bin/sh
[ "\$1 \$2" = "agents --json" ] || exit 0
printf '[{"id":"3f9a1c20","sessionId":"3f9a1c20-1111-4222-8333-444455556666","name":"fix the crash","kind":"background","state":"blocked","cwd":"%s"},' "$there"
printf '{"id":"7c2e5b11","sessionId":"7c2e5b11-1111-4222-8333-444455556666","name":"review the fix","kind":"background","state":"working","cwd":"%s"}]\n' "$there"
CLAUDE
    chmod +x "$1/bin/claude"
    echo "$d"
}

# make_fleet, plus a worktree named crash: crash and login-crash each hold
# one running background session with an inbox, what wt session list, send
# and stop find. An inbox is a socket a listener reads and discards, in $2,
# a directory of its own under /tmp (a socket path has a length limit
# TMPDIR can exceed), beside b.sock, a socket a reply could go to. The
# registry under the case's own CLAUDE_CONFIG_DIR names each; a listener's
# pid is its session's. The listeners are killed when the case ends, or exit
# after a minute unused. claude stop stops nothing.
make_inbox() {
    local d; d=$(make_fleet "$1")
    (cd "$d" && "$WT" new fix/crash --no-setup >/dev/null 2>&1)
    mkdir -m 700 "$2"
    mkdir -p "$1/claude/sessions" "$1/bin"
    local crash lc
    crash=$(inbox_session "$1" "$2" 7c2e5b11)
    lc=$(inbox_session "$1" "$2" 3f9a1c20)
    cat > "$1/bin/claude" <<CLAUDE
#!/bin/sh
case "\$1 \$2" in
  'agents --json')
    printf '[{"id":"7c2e5b11","sessionId":"7c2e5b11-1111-4222-8333-444455556666","name":"review the fix","kind":"background","state":"working","pid":$crash,"cwd":"%s"},' "$(cd "$1/work/myrepo_wt/fix_wt/crash" && pwd -P)"
    printf '{"id":"3f9a1c20","sessionId":"3f9a1c20-1111-4222-8333-444455556666","name":"fix the crash","kind":"background","state":"working","pid":$lc,"cwd":"%s"}]\n' "$(cd "$1/work/myrepo_wt/fix_wt/login-crash" && pwd -P)"
    ;;
  stop*) echo "stopped \$2" ;;
esac
exit 0
CLAUDE
    chmod +x "$1/bin/claude"
    echo "$d"
}
# inbox_session <case dir> <socket dir> <id>: starts the listener for
# session <id>, registers it, and prints its pid.
inbox_session() {
    python3 -c '
import os, socket, sys
d, name = sys.argv[1], sys.argv[2]
if not os.path.exists(os.path.join(d, "b.sock")):
    socket.socket(socket.AF_UNIX).bind(os.path.join(d, "b.sock"))
s = socket.socket(socket.AF_UNIX)
s.bind(os.path.join(d, name))
s.listen(8)
s.settimeout(60)
while True:
    try:
        c, _ = s.accept()
    except socket.timeout:
        sys.exit(0)
    c.settimeout(5)
    try:
        while c.recv(65536):
            pass
    except OSError:
        pass
    c.close()
' "$2" "$3.sock" </dev/null >/dev/null 2>&1 &
    local pid=$!
    echo "$pid" >> "$1/inbox.pid"
    for _ in 1 2 3 4 5 6 7 8 9 10; do [ -S "$2/$3.sock" ] && break; sleep 0.2; done
    printf '{"pid":%s,"sessionId":"%s-1111-4222-8333-444455556666","messagingSocketPath":"%s"}\n' \
        "$pid" "$3" "$2/$3.sock" > "$1/claude/sessions/$pid.json"
    echo "$pid"
}

# make_plain, plus a GitHub remote and a fake `gh` first on the PATH that
# answers for one open pull request, #12 on portal_fixes, and performs
# `pr checkout` by creating that branch where it is run — which is the whole
# of what wt asks of it. Nothing here reaches github.com.
make_gh() {
    local d; d=$(make_plain "$1")
    local head=${2:-portal_fixes}
    git -C "$d" remote set-url origin git@github.com:demo/myrepo.git
    mkdir -p "$1/bin"
    cat > "$1/bin/gh" <<GH
#!/bin/sh
pr='{"number":12,"title":"Invoices keep their totals","headRefName":"$head","baseRefName":"main","headRefOid":"deadbeef","isDraft":false,"state":"OPEN","reviewDecision":"","isCrossRepository":false,"author":{"login":"someone"},"headRepositoryOwner":{"login":"demo"},"url":"https://github.com/demo/myrepo/pull/12"}'
head_nodes() { case "\$1" in '$head') printf '%s' "\$pr" ;; esac; }
GH
    cat >> "$1/bin/gh" <<'GH'
graphql() {
  case "$*" in
    *viewer*)
      printf '{"data":{"viewer":{"login":"morgan"},"repository":{"pullRequests":{"nodes":[%s]}}}}\n' "$pr"
      return ;;
  esac
  printf '{"data":{"repository":{'
  first=1
  for a in "$@"; do
    case "$a" in
      b[0-9]*=*)
        [ $first -eq 1 ] || printf ','
        first=0
        printf '"%s":{"nodes":[%s]}' "${a%%=*}" "$(head_nodes "${a#*=}")"
        ;;
    esac
  done
  printf '}}}\n'
}
GH
    cat >> "$1/bin/gh" <<GH
case "\$1 \$2" in
  'auth status') exit 0 ;;
  '--version ') echo 'gh version 2.100.0 (2026-09-03)' ;;
  'api graphql') graphql "\$@" ;;
  'pr list') printf '[%s]\n' "\$pr" ;;
  'pr view') [ "\$3" = 12 ] && printf '%s\n' "\$pr" || { echo 'no pull requests found' >&2; exit 1; } ;;
  'pr checkout') [ "\$3" = 12 ] && git checkout -q -b '$head' || exit 1 ;;
esac
GH
    chmod +x "$1/bin/gh"
    echo "$d"
}

# make_gh where the pull request is on a branch of this repository's own
# convention, with its worktree already checked out — what `wt pr open` needs
# something to open.
make_ghwork() {
    local d; d=$(make_gh "$1" fix_wt/login-crash)
    (cd "$d" && PATH="$1/bin:$PATH" "$WT" pr checkout 12 --no-setup) >/dev/null 2>&1
    echo "$d"
}

# check <mode> <cwd-under-case-dir|""> <prereq|""> <example verbatim> [expect]
# expect is "ok" by default, or "fail" for an example whose documented answer
# outside a terminal is a refusal — the picker has nobody to ask. "says:<text>"
# is a refusal that must also print <text>, for a command that starts nothing
# here and has only its words to be checked by.
check() {
    local mode=$1 where=$2 prereq=$3 example=$4 expect=${5:-ok}
    n=$((n+1))
    RAN+=("$example")
    if [[ $mode == launchd* ]] && [ "$(uname)" != Darwin ]; then
        printf 'skip %s (launchd; not on this platform)\n' "$example"
        return
    fi
    local dir="$BASE/case$n"; mkdir -p "$dir"
    # The user settings are this case's own: `wt config set` writes a real
    # file, and the developer's must never be the one an example edits.
    export XDG_CONFIG_HOME="$dir/xdg"
    local repo socks
    case $mode in
        plain) repo=$(make_plain "$dir");;
        noconf) repo=$(make_noconf "$dir");;
        worktrees) repo=$(make_worktrees "$dir");;
        sync) repo=$(make_sync "$dir");;
        resume) repo=$(make_resume "$dir");;
        sweep) repo=$(make_sweep "$dir");;
        refs) repo=$(make_refs "$dir");;
        refsrun) repo=$(make_refsrun "$dir");;
        moved) repo=$(make_moved "$dir");;
        fleet) repo=$(make_fleet "$dir");;
        keep|launchd) repo=$(make_keep "$dir"); prereq="export HOME=$dir/home PATH=$dir/bin:\$PATH; $prereq";;
        keepfleet|launchdfleet) repo=$(make_keepfleet "$dir"); prereq="export HOME=$dir/home PATH=$dir/bin:\$PATH; $prereq";;
        sessions) repo=$(make_sessions "$dir"); prereq="export PATH=$dir/bin:\$PATH WT_ROOTS=$dir; $prereq";;
        inbox) socks=/tmp/wt-ex.$$.$n; repo=$(make_inbox "$dir" "$socks")
            prereq="export PATH=$dir/bin:\$PATH CLAUDE_CONFIG_DIR=$dir/claude SOCKS=$socks ID=7c2e5b11-1111-4222-8333-444455556666; echo hello > q.txt; echo hello > q; echo hello > question.txt; $prereq";;
        gh) repo=$(make_gh "$dir"); prereq="export PATH=$dir/bin:\$PATH; $prereq";;
        ghwork) repo=$(make_ghwork "$dir"); prereq="export PATH=$dir/bin:\$PATH; $prereq";;
        branch) repo=$(make_plain "$dir"); git -C "$repo" branch fix_wt/login-crash;;
        remote) repo=$(make_plain "$dir"); git -C "$repo" branch -q -D release-2.1;;
    esac
    local cwd=$repo
    [ -n "$where" ] && cwd="$dir/$where"
    local out status
    out=$(cd "$cwd" && { [ -n "$prereq" ] && eval "$prereq" >/dev/null 2>&1; eval "$example"; } 2>&1 </dev/null); status=$?
    if [ -f "$dir/inbox.pid" ]; then xargs kill < "$dir/inbox.pid" 2>/dev/null; rm -rf "${socks:?}"; fi
    case $expect in
        fail) [ $status -ne 0 ] && status=0 || status=1;;
        says:*)
            if [ $status -ne 0 ] && [[ $out == *"${expect#says:}"* ]]; then status=0; else status=1; fi;;
    esac
    if [ $status -eq 0 ]; then
        pass=$((pass+1)); printf 'ok   %s\n' "$example"
    else
        fail=$((fail+1)); FAILED+=("$example")
        printf 'FAIL %s\n     exit %d: %s\n' "$example" "$status" "$(echo "$out"|tail -2|tr '\n' '|')"
    fi
}
SHELL_LAYER="source $SRC/shell/wt.sh"

check plain     "" "" 'wt new fix/login-crash'
check worktrees "" "$SHELL_LAYER" 'wt cd login-crash'
check worktrees "" "" 'wt list'
check sync      "" "" 'wt sync'
check worktrees "" "" 'wt remove login-crash'

check plain "" "" 'wt new fix/login-crash'
check plain "" "" 'wt new login-crash'
check plain "" "" 'wt new fix/login-crash --base v2.1'
check plain "" "" 'wt new spike/idea --no-setup'
check plain "" "" 'wt new fix/login-crash --skip-build'
check plain "" "" 'wt new spike/idea --skip-build --no-superset'
check plain "" "" 'wt new spike/idea --no-build --no-superset'
check plain "" "" 'wt new spike/idea --no-build --no-cache --no-superset'
check plain "" "" 'wt new login-crash --base v2.1'
check plain "" "" 'wt new spike/idea --no-setup --dry-run'
check plain "" "" 'wt new fix/x --json --expect 1:0123abcd' fail

check branch "" "" 'wt checkout fix_wt/login-crash'
check plain  "" "" 'wt checkout release-2.1 rel21'
check plain  "" "" 'wt checkout release-2.1 --no-setup'
check plain  "" "" 'wt checkout release-2.1 --skip-build'
check plain  "" "" 'wt checkout release-2.1 --no-build'
check plain  "" "" 'wt checkout release-2.1 --no-superset'
check remote "" "" 'wt checkout origin/release-2.1 rel21 --dry-run'
check remote "" "" 'wt checkout release-2.1 rel21'
check plain  "" "" 'wt checkout release-2.1 --no-build --no-superset'
check plain  "" "" 'wt checkout release-2.1 --no-build --no-cache --no-superset'
check plain  "" "" 'wt checkout release-2.1 --json --expect 1:0123abcd' fail

check worktrees "" "$SHELL_LAYER" 'wt cd login'
check worktrees myrepo_wt/fix_wt/login-crash "$SHELL_LAYER" 'wt cd .'
check worktrees "" "$SHELL_LAYER" 'wt cd /'
check worktrees "" "$SHELL_LAYER" 'wt cd'
check worktrees "" "$SHELL_LAYER" 'wt exec login-crash git status'
check worktrees "" "$SHELL_LAYER" 'wt exec login-crash make test'
check worktrees "" "$SHELL_LAYER" 'wt exec / git log --oneline -5'
check worktrees myrepo_wt/fix_wt/login-crash "$SHELL_LAYER" 'wt exec . make test'

# Outside a terminal wt attach starts nothing and exits non-zero, having
# found the session: each line is checked by what only that answer says.
check sessions "" "$SHELL_LAYER" 'wt attach login-crash' 'says:2 can be attached; name one: wt attach login-crash <session>'
check sessions "" "$SHELL_LAYER" 'wt attach login-crash review' 'says:claude attach 7c2e5b11'
check sessions "" "$SHELL_LAYER" 'wt attach 3f9a1c20' 'says:claude attach 3f9a1c20'
check sessions myrepo_wt/fix_wt/login-crash "$SHELL_LAYER" 'wt attach' 'says:review the fix  working      background 7c2e5b11'
check sessions "" "$SHELL_LAYER" 'wt attach login-crash --resume' 'says:--resume would open its conversation a second time'

# Each session has an inbox a listener reads, and claude stop stops
# nothing. The reply-to line names a socket in /tmp/cc-socks, which is where
# a real claude keeps them: it is run with the case's own socket directory
# substituted, and the printed line recorded as run.
check inbox "" "" 'wt session list login-crash'
check inbox "" "" 'wt session list --json'
check inbox "" "" 'wt session send login-crash < question.txt'
check inbox "" "" 'wt session list'
check inbox "" "" 'wt session list --all --json --no-inbox-check'
check inbox "" "" 'wt session list --roots work'
check inbox "" "" 'wt session list --profile api'
check inbox "" "" 'wt session send crash < q.txt'
check inbox "" "" 'wt session send crash review --message-file q.txt'
check inbox "" "" 'wt session send crash --from-name bot --reply-to uds:$SOCKS/b.sock < q'
RAN+=('wt session send crash --from-name bot --reply-to uds:/tmp/cc-socks/b.sock < q')
check inbox "" "" 'wt session send crash --expect-session $ID < q'
check inbox "" "" 'wt session send crash --dry-run --json < q'
check inbox "" "" 'wt session stop crash'
check inbox "" "" 'wt session stop crash review'
check inbox "" "" 'wt session stop crash --expect-session $ID'
check inbox "" "" 'wt session stop crash --dry-run --json'

check worktrees "" "" 'wt ls'
check worktrees "" "" 'wt list | cat'
check worktrees "" "" 'wt list --no-pr'
check worktrees "" "" 'wt list --wide'
check worktrees "" "" 'wt list --refresh'
check worktrees "" "" 'wt status'
check worktrees "" "" 'wt status | grep dirty'
check sync      "" "" 'wt status login-crash'
check sync      myrepo_wt/fix_wt/login-crash "" 'wt status .'
check worktrees "" "" 'wt find login'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt find .'
check worktrees "" "" 'wt find /'
check worktrees "" "" 'wt find login --candidates'

check worktrees "" "" 'wt migrate login-crash'
check worktrees "" "" 'wt migrate ../myrepo-login-crash'
check worktrees "" "" 'wt migrate fix/login-crash chore/tidy'
check worktrees "" "" 'wt migrate login-crash --dry-run'
check worktrees "" "" 'wt migrate login-crash --force'

check worktrees "" "" 'wt adopt ../myrepo-login-crash'
check worktrees "" "" 'wt adopt ../myrepo-login-crash --relocate'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt adopt . --skip-build'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt adopt . --no-build'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt adopt . --no-cache'

check worktrees myrepo_wt/fix_wt/login-crash "" 'wt setup'
check worktrees myrepo-login-crash           "" 'wt setup ../myrepo'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt setup --skip-build'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt setup --source superset'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt setup --no-build'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt setup --no-cache'

check worktrees "" "" 'wt remove fix/login-crash'
check worktrees "" "" 'wt remove login-crash --yes'
check worktrees "" "" 'wt remove login-crash --force'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt remove --me'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt remove .'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt remove . --force'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt remove . --force=idle-sessions'
check worktrees "" "mkdir -p ../trash" 'wt remove login-crash --move-to ../trash/lc'
check worktrees "" "" 'wt remove login-crash --reap'
check moved "" "" 'wt restore ../trash/lc'
check moved "" "" 'wt restore ../trash/lc --dry-run'
check moved "" "" 'wt restore ../trash/lc --json'
check moved "" "" 'wt purge ../trash/lc' fail
check moved "" "" 'wt purge ../trash/lc --dry-run'
check moved "" "" 'wt purge ../trash/lc --yes'
check moved "" "" 'wt purge ../trash/lc --json'
check moved "" "" 'wt purge ../trash/lc --yes --json --expect 1:0123abcd' fail

check refs    "" "" 'wt refs sweep --dry-run'
check refsrun "" "" 'wt refs swept'
check refsrun "" "" 'wt refs restore 20260930T091500Z-3f2a'
check refs    "" "" 'wt refs sweep --remote --no-fetch --yes'
check refs    "" "" 'wt refs sweep --only refs/heads/backup/x --only refs/tags/safe-1'
check refs    "" "" 'wt refs sweep --yes --json --expect rs1-0a1b --run-id 20260930T091500Z-3f2a' fail
check refsrun "" "" 'wt refs swept --json'
check refsrun "" "" 'wt refs restore 20260930T091500Z-3f2a --dry-run'
check refsrun "" "" 'wt refs restore 20260930T091500Z-3f2a --yes'
check refsrun "" "" 'wt refs restore 20260930T091500Z-3f2a --only refs/heads/backup/x --yes'
check refsrun "" "" 'wt refs restore 20260930T091500Z-3f2a --yes --json --expect rr1-0123abcd' fail
check refsrun "" "" 'wt refs purge --older-than 30d --dry-run'
check refsrun "" "" 'wt refs purge 20260930T091500Z-3f2a --yes'
check refsrun "" "" 'wt refs purge --older-than 30d --yes --json --expect rp1-0123abcd' fail

check sweep "" "" 'wt sweep'
check fleet "" "" 'wt sweep --all --yes'
check fleet "" "" 'wt sweep --roots work'
check fleet "" "" 'wt sweep --roots work --yes'
check fleet "" "" 'wt sweep --roots work --yes --reap'
check fleet "" "" 'wt sweep --profile api'
check fleet "" "" 'wt repos'
check fleet "" "" 'wt repos --roots work,oss'
check fleet "" "" 'wt repos --profile api'
check fleet "" "" 'wt repos --paths'
check fleet "" "" 'wt repos --all --paths'
check fleet "" "" 'wt list --all --no-pr'
check fleet "" "" 'wt list --roots work --refresh'
check fleet "" "" 'wt list --profile api --no-sessions'
check fleet "" "" 'wt status --all | grep behind'
check fleet "" "" 'wt status --roots work'
check fleet "" "" 'wt status --roots work --no-pr'
check ghwork "" "" 'wt status login-crash --refresh'
check fleet "" "" 'wt status --profile api'
check fleet "" "" 'wt doctor --all'
check fleet "" "" 'wt doctor --roots work'
check fleet "" "" 'wt doctor --profile api'
check fleet "" "" 'wt sweep --all --dry-run'
check fleet "" "" 'wt sweep --profile api --no-fetch'
check worktrees "" "" 'wt remove login-crash --dry-run'
check worktrees "" "" 'wt remove login-crash --dry-run --json --keep-superset'
check worktrees "" "" 'wt remove login-crash --yes --json --expect 1:0123abcd' fail
check plain "" "" 'wt config set root.work ~/src/work'
check sweep "" "" 'wt sweep --no-fetch'
check sweep "" "mkdir -p ../trash" 'wt sweep --move-to ../trash/sw'
check sweep "" "" 'wt sweep --yes'
check sweep "" "" 'wt sweep --yes --json --keep-superset --expect 1:0123abcd' fail

check noconf "" "" 'wt init'
check noconf "" "" 'wt init --yes'
check plain  "" "" 'wt init --force'

check gh "" "" 'wt pr list'
check gh "" "" 'wt pr ls'
check gh "" "" 'wt pr list | cat'
check gh "" "" 'wt pr checkout' fail
check gh "" "" 'wt pr checkout 12'
check gh "" "" 'wt pr co 12'
check gh "" "" 'wt pr checkout 12 --no-setup'
check gh "" "" 'wt pr checkout 12 --skip-build'
check gh "" "" 'wt pr checkout 12 --no-build'
check gh "" "" 'wt pr checkout 12 --no-build --no-cache'
check gh "" "" 'wt pr checkout 12 --no-superset'
check ghwork myrepo_wt/fix_wt/login-crash "" 'wt pr open'
check ghwork "" "" 'wt pr open login-crash'

check plain "" "" 'wt config'
check plain "" "" 'wt config --shell'
check plain "" "" 'wt config path'
check plain "" "" 'wt config get superset'
check plain "" "" 'wt config get github'
check plain "" "" 'wt config set superset true'
check plain "" "" 'wt config set github false'
check plain "" "" 'wt config unset superset'
check plain "" "" 'wt config unset github'
check plain "" "" 'wt config get branch_suffix'
check plain "" "" 'wt config set branch_suffix ""'
check plain "" "" 'wt config unset branch_suffix'
check plain "" "" 'wt config get type_names'
check plain "" "" 'wt config set type_names "feat=feature docs=doc"'
check plain "" "" 'wt config unset type_names'
check plain "" "" 'wt doctor'
check worktrees "" "" 'wt doctor; echo $?'
check plain     "" "" 'wt path fix/login-crash'
check worktrees "" "" 'wt path login-crash'
check worktrees "" "" 'wt path fix_wt/login-crash'
check worktrees "" "" 'wt path /'
check plain     "" "" 'wt branch fix/login-crash'
check worktrees "" "" 'wt branch login-crash'
check worktrees "" "" 'wt branch /'
check worktrees myrepo_wt/fix_wt/login-crash "" 'wt port'
check plain     "" "" 'wt port fix/login-crash'
check worktrees "" "" 'wt port /'
check plain "" "" 'wt branch-strip fix_wt/login-crash'
check plain "" "" 'wt branch-strip feat_wt/api-tidy'
check plain "" "" 'wt branch-strip main'
check plain "" "" 'wt about'
check plain "" "" 'wt schema'
check plain "" "" 'wt schema up'
check plain "" "" 'wt schema sync-run'
check plain "" "" 'wt schema status > wt-status.schema.json'
check plain "" "" 'wt version'
check plain "" "" 'wt shell'
check plain "" "" 'wt shell --compat'
check plain "" "" 'wt --version'

check sync myrepo_wt/fix_wt/login-crash "" 'wt up'
check sync myrepo_wt/fix_wt/login-crash "" 'wt up --push --no-ff-trunk'
check sync "" "" 'wt up login-crash'
check sync myrepo_wt/fix_wt/login-crash "" 'wt up --no-fetch --yes'
check sync myrepo_wt/fix_wt/login-crash "" 'wt up --no-push'
check sync myrepo_wt/fix_wt/login-crash "" 'wt up --yes --no-push --json'
check sync myrepo_wt/fix_wt/login-crash "" 'wt up --json --expect 1:0123abcd --allow-diverged' fail
check sync myrepo_wt/fix_wt/login-crash "" 'wt status . --json'
check sync myrepo_wt/fix_wt/login-crash "" 'wt up -y --force --no-fetch'
check sync "" "" 'wt sync rebase login-crash --force --allow-diverged'
check sync "" "" 'wt sync --no-fetch --json'
check sync "" "" 'wt sync login-crash'
check sync "" "" 'wt sync login-crash --rebase'
check sync "" "" 'wt sync --rebase'
check sync "" "" 'wt sync rebase login-crash'
check sync "" "" 'wt sync rebase login-crash api-tidy'
check sync "" "" 'wt sync rebase --no-fetch'
check sync "" "" 'wt sync rebase login-crash api-tidy --yes --json --expect 1:0123abcd' fail
check sync "" "" 'wt sync rebase login-crash --push'
check sync "" "" 'wt sync login-crash --rebase --no-push'
check fleet work/myrepo_wt/fix_wt/login-crash "" 'wt sync . --rebase --if-ready'
check fleet "" "" 'wt sync --all --rebase --if-ready'
check fleet "" "" 'wt sync --profile api'
check fleet "" "" 'wt sync rebase login-crash --if-ready'
check fleet "" "" 'wt sync rebase --all --no-fetch --push'
check fleet "" "" 'wt sync rebase --profile api --if-ready --no-ff-trunk'
check fleet "" "" 'wt sync --roots work --rebase --no-push'
check resume "" "" 'wt sync resume login-crash'
check resume "" "" 'wt sync resume fix/login-crash --json'
check resume "" "" 'wt sync resume login-crash --no-push'
check resume "" "" 'wt sync resume login-crash --yes'
check resume "" "" 'wt sync login-crash --resume --push'
check sync "" 'wt sync rebase login-crash --yes' 'wt sync undo login-crash'
check sync "" 'wt sync rebase login-crash --yes' 'wt sync undo login-crash --force'
check sync "" 'wt sync rebase login-crash --yes' 'wt sync login-crash --undo --force'
check sync "" 'wt sync rebase login-crash --yes' 'wt sync login-crash --undo --yes'
check sync "" 'wt sync rebase login-crash --yes' 'wt sync undo login-crash --json'
check sync "" "" 'wt sync push-to login-crash'
check sync "" "" 'wt sync push-to login-crash origin/login-crash-2'
check sync "" 'wt sync push-to login-crash origin/login-crash-2' 'wt sync push-to login-crash --unset'
check sync "" "" 'wt sync doctor'
check sync "" "" 'wt sync doctor --fix'
check sync "" "" 'wt sync doctor --prune'
check keep "" "" 'wt sync keep'
check keep "" "" 'wt sync keep once'
check keep "" "" 'wt sync keep status'
check keep "" "" 'wt sync keep once --no-push'
check keep "" "" 'wt sync keep once --no-ff-trunk'
check keep "" "" 'wt sync keep once --every 1h'
check launchd "" "" 'wt sync keep start'
check launchd "" "" 'wt sync keep start --no-push'
check launchd "" 'wt sync keep start' 'wt sync keep stop'
check launchdfleet "" "" 'wt sync keep start --profile api --every 1h'
check launchdfleet "" "" 'wt sync keep start --all --dry-run'
check launchdfleet "" "" 'wt sync keep start --roots work --yes'
check keepfleet "" "" 'wt sync keep status --all'
check keepfleet "" "" 'wt sync keep status --roots work'
check keepfleet "" "" 'wt sync keep status --profile api'
check launchdfleet "" 'wt sync keep start --all --yes' 'wt sync keep stop --all --dry-run'
check launchdfleet "" 'wt sync keep start --all --yes' 'wt sync keep stop --roots work'
check launchdfleet "" 'wt sync keep start --all --yes' 'wt sync keep stop --profile api'

check plain     "" "" 'wt hook claude-create <<< '"'"'{"name":"fix/login-crash"}'"'"''
check worktrees "" "" 'wt hook claude-remove <<< '"'"'{"name":"login-crash"}'"'"''
# The path form carries a placeholder; a real path is substituted for it, and
# the printed line is recorded as run so the coverage check below accepts it.
check worktrees "" "" 'wt hook claude-remove <<< "{\"path\":\"$PWD/../myrepo-old\"}"'
RAN+=('wt hook claude-remove <<< '"'"'{"path":"/abs/path/to/worktree"}'"'"'')

echo
echo "$pass/$n examples ran clean, $fail failed"
for f in "${FAILED[@]:-}"; do [ -n "$f" ] && echo "  FAILED: $f"; done

# command_paths <path>: <path> and every command under it, one per line, as
# the binary's own completion lists them. It runs from $BASE, outside any
# repository, and keeps only completions with a description, so a work name
# is never taken for a command.
command_paths() {
    local sub
    printf '%s\n' "$1"
    while IFS= read -r sub; do
        case $sub in help|completion) continue;; esac
        command_paths "${1:+$1 }$sub"
    done < <(cd "$BASE" && $WT __complete $1 '' 2>/dev/null | awk -F'\t' 'NF > 1 {print $1}')
}

# Coverage: every example the binary prints must appear above, verbatim. The
# commands are read from the binary too, so a new one is covered without being
# listed here; hook and branch-strip are hidden from completion, so they are
# named.
echo
missing=0
while IFS= read -r cmdpath; do
    while IFS= read -r line; do
        found=0
        for r in "${RAN[@]}"; do
            [ "$r" = "$line" ] && { found=1; break; }
            case "$r" in "$line"*) found=1; break;; esac
        done
        if [ $found -eq 0 ]; then echo "  NOT VERIFIED: $line"; missing=$((missing+1)); fi
    done < <($WT $cmdpath --help 2>/dev/null | awk '
        /^Examples:/ {f=1; next}
        f && /^[^ ]/ {f=0}
        f && /^  wt / {sub(/^  /, ""); sub(/[[:space:]]*#.*$/, ""); sub(/[[:space:]]*$/, ""); print}')
done < <(command_paths ""; command_paths hook; command_paths branch-strip)
echo "$missing printed examples were not run verbatim"
echo "fixtures under $BASE"
[ "$fail" -eq 0 ] && [ "$missing" -eq 0 ]
