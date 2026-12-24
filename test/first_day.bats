#!/usr/bin/env bats
# The first day with wt: a clone with an origin and no wt configuration at all.
# What works is held here from end to end. The tests named "today" hold an
# outcome that is to change, so that the change turns the test round.

load helpers
bats_require_minimum_version 1.5.0

setup() {
    export PATH="$BATS_TEST_DIRNAME/../bin:$PATH"
    # As git reports it: on macOS /var is a symlink to /private/var.
    HERE=$(cd "$BATS_TEST_TMPDIR" && pwd -P)
    git init -q --bare "$HERE/origin.git"
    git clone -q "$HERE/origin.git" "$HERE/colleague"
    land first app.txt one
    git clone -q "$HERE/origin.git" "$HERE/shop"
    cd "$HERE/shop"
    WTS="$HERE/shop_wt"
}

# land <message> <file> <content>: a colleague's commit on origin's main.
land() {
    git -C "$HERE/colleague" pull -q origin main 2>/dev/null || true
    commit_in "$HERE/colleague" "$@"
    git -C "$HERE/colleague" push -q origin HEAD:main
}

# commit_in <dir> <message> <file> <content>
commit_in() {
    printf '%s\n' "$4" > "$1/$3"
    git -C "$1" add "$3"
    git -C "$1" commit -qm "$2"
}

# merge_on_origin <branch>: what merging its pull request leaves.
merge_on_origin() {
    git -C "$HERE/colleague" pull -q origin main
    git -C "$HERE/colleague" fetch -q origin "$1"
    git -C "$HERE/colleague" merge -q --no-ff -m "merge $1" FETCH_HEAD
    git -C "$HERE/colleague" push -q origin HEAD:main
}

tip() { git -C "$HERE/shop" rev-parse --verify --quiet "$1"; }

@test "first day: new, list, up, remove and the way back from it" {
    run --separate-stderr wt new fix/login
    [ "$status" -eq 0 ]
    [ "$output" = "$WTS/fix_wt/login" ]
    [ "$(git -C "$WTS/fix_wt/login" symbolic-ref HEAD)" = refs/heads/fix_wt/login ]
    commit_in "$WTS/fix_wt/login" "fix login" login.txt fixed

    run --separate-stderr wt list
    [ "$status" -eq 0 ]
    [[ "$output" == *"fix_wt/login"*"$WTS/fix_wt/login"* ]]

    land second other.txt two
    run wt up login --no-push
    [ "$status" -eq 0 ]
    [ "$(tip refs/heads/fix_wt/login~1)" = "$(git -C "$HERE/origin.git" rev-parse main)" ]
    [ "$(cat "$WTS/fix_wt/login/login.txt" "$WTS/fix_wt/login/other.txt")" = $'fixed\ntwo' ]

    git -C "$WTS/fix_wt/login" push -q -u origin fix_wt/login
    merge_on_origin fix_wt/login
    git fetch -q origin
    merged=$(tip refs/heads/fix_wt/login)
    run wt remove login --yes
    [ "$status" -eq 0 ]
    [ ! -e "$WTS/fix_wt/login" ]
    run ! tip refs/heads/fix_wt/login

    pin=$(git for-each-ref --format='%(refname)' 'refs/wt-swept/*/heads/fix_wt/login')
    run_id=${pin#refs/wt-swept/}
    run wt refs restore "${run_id%%/*}" --yes
    [ "$status" -eq 0 ]
    [ "$(tip refs/heads/fix_wt/login)" = "$merged" ]
}

@test "first day: sweep takes what is merged and leaves what is not" {
    wt new chore/tidy > /dev/null 2>&1
    wt new feat/search > /dev/null 2>&1
    commit_in "$WTS/chore_wt/tidy" tidy tidy.txt tidy
    commit_in "$WTS/feat_wt/search" search search.txt search
    search=$(tip refs/heads/feat_wt/search)
    git -C "$WTS/chore_wt/tidy" push -q -u origin chore_wt/tidy
    merge_on_origin chore_wt/tidy

    before=$(git for-each-ref refs/heads)
    run wt sweep
    [ "$status" -eq 0 ]
    [[ "$output" == *--yes* ]]
    [ -e "$WTS/chore_wt/tidy" ]
    [ -e "$WTS/feat_wt/search" ]
    [ "$(git for-each-ref refs/heads)" = "$before" ]

    run wt sweep --yes
    [ "$status" -eq 0 ]
    [ ! -e "$WTS/chore_wt/tidy" ]
    run ! tip refs/heads/chore_wt/tidy
    [ -n "$(git for-each-ref 'refs/wt-swept/*/heads/chore_wt/tidy')" ]
    [ -e "$WTS/feat_wt/search/search.txt" ]
    [ "$(tip refs/heads/feat_wt/search)" = "$search" ]
}

@test "first day, today: a conflict is refused, and wt starts no rebase to resolve it in" {
    wt new feat/greeting > /dev/null 2>&1
    commit_in "$WTS/feat_wt/greeting" mine app.txt mine
    mine=$(tip refs/heads/feat_wt/greeting)
    land theirs app.txt theirs

    run wt up greeting --no-push
    [ "$status" -eq 1 ]
    [[ "$output" == *"wt sync greeting"* ]]
    run wt sync greeting
    [ "$status" -eq 0 ]
    [[ "$output" == *app.txt* ]]
    run wt sync rebase greeting --no-push
    [ "$status" -eq 1 ]
    [[ "$output" == *"declares no .wt-sync.yaml"* ]]
    [ "$(tip refs/heads/feat_wt/greeting)" = "$mine" ]
    [ "$(git -C "$WTS/feat_wt/greeting" status --porcelain=v2 --branch | grep -c '^[12u?]')" -eq 0 ]
    [ ! -e "$(git -C "$WTS/feat_wt/greeting" rev-parse --absolute-git-dir)/rebase-merge" ]
}

@test "first day, today: an unmerged branch is kept under another name, and checkout makes the old name from origin" {
    wt new fix/login > /dev/null 2>&1
    commit_in "$WTS/fix_wt/login" pushed login.txt one
    git -C "$WTS/fix_wt/login" push -q -u origin fix_wt/login
    pushed=$(tip refs/heads/fix_wt/login)
    commit_in "$WTS/fix_wt/login" "not pushed" login.txt two
    newest=$(tip refs/heads/fix_wt/login)

    run wt remove login --yes
    [ "$status" -eq 0 ]
    [[ "$output" == *"branch kept as login"* ]]
    [ "$(tip refs/heads/login)" = "$newest" ]
    run ! tip refs/heads/fix_wt/login

    run wt checkout fix_wt/login
    [ "$status" -eq 0 ]
    [ "$(tip refs/heads/fix_wt/login)" = "$pushed" ]
    [ "$(tip refs/heads/login)" = "$newest" ]
}

@test "first day, today: remove . leaves the shell in the folder that is gone" {
    source "$BATS_TEST_DIRNAME/../shell/wt.sh"
    wt new fix/login > /dev/null 2>&1
    cd "$WTS/fix_wt/login"
    wt remove . --yes > /dev/null 2>&1
    [ ! -e "$WTS/fix_wt/login" ]
    [ "$PWD" = "$WTS/fix_wt/login" ]
    run wt list
    [ "$status" -eq 1 ]
}

@test "first day, today: with no commit or no origin, the advice is a command that fails too" {
    git init -q "$HERE/alone"
    cd "$HERE/alone"
    run wt new feat/search
    [ "$status" -eq 1 ]
    [[ "$output" == *'`wt init`'* ]]
    run wt init
    [ "$status" -eq 1 ]

    git commit -q --allow-empty -m first
    run wt new feat/search
    [ "$status" -eq 0 ]
    run wt sync
    [ "$status" -eq 1 ]
    [[ "$output" == *"git fetch origin"* ]]
    run git fetch origin
    [ "$status" -ne 0 ]
}
