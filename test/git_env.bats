#!/usr/bin/env bats
# git names its repository in the environment of what it runs: an alias, a hook
# and a rebase's --exec in a linked worktree all get GIT_DIR. wt answers there
# as in a plain shell in the same folder.

load helpers
bats_require_minimum_version 1.5.0

setup() {
    export PATH="$BATS_TEST_DIRNAME/../bin:$PATH"
    HERE=$(cd "$BATS_TEST_TMPDIR" && pwd -P)
    export WT_ROOTS="$HERE"
    make_repo "$HERE/shop"
    cd "$HERE/shop"
    git add -A
    git commit -qm first
    wt new feat/clean --no-setup 2>/dev/null
    wt new feat/work --no-setup 2>/dev/null
    CLEAN="$HERE/shop_wt/feat_wt/clean" WORK="$HERE/shop_wt/feat_wt/work"
    echo work > "$WORK/work.txt"
    git -C "$WORK" add work.txt
    git -C "$WORK" commit -qm "work of its own"
    echo more >> "$WORK/work.txt"
    cd "$CLEAN"
}

# through <way> <script>: git runs the script in the current worktree.
through() {
    case $1 in
        alias) git -c "alias.x=!$2" x ;;
        hook)
            cp "$2" "$HERE/shop/.git/hooks/post-commit"
            git commit -q --allow-empty -m empty
            rm "$HERE/shop/.git/hooks/post-commit"
            ;;
        exec) git rebase -q --force-rebase --exec "$2" HEAD~1 ;;
    esac
}

# same <way> <command>: what git runs so prints and ends as it does with git's
# variables gone, in the same place at the same moment.
same() {
    local t="$BATS_TEST_TMPDIR"
    cat > "$t/run.sh" <<SCRIPT
#!/bin/sh
[ -n "\$GIT_DIR" ] || echo "git set no GIT_DIR" > "$t/unset"
$2 > "$t/got" 2>&1; echo "exit \$?" >> "$t/got"
unset \$(git rev-parse --local-env-vars)
$2 > "$t/want" 2>&1; echo "exit \$?" >> "$t/want"
SCRIPT
    chmod +x "$t/run.sh"
    rm -f "$t/got" "$t/want"
    through "$1" "$t/run.sh"
    echo "$1: $2"
    [ ! -e "$t/unset" ]
    diff "$t/want" "$t/got"
}

each_the_same() {
    local cmd
    git commit -q --allow-empty -m "to rebase"
    for cmd in "wt list" "wt list --json" "wt status work" "wt remove work --dry-run" \
        "wt remove work --dry-run --json" "wt new feat/next --dry-run --json" "wt sync doctor" \
        "wt sweep --all --dry-run" "cd $WORK && wt status"; do
        same "$1" "$cmd"
    done
}

# The two worktrees hold the same files here, so only the branch tells them apart.
@test "from an alias, remove judges the worktree it was given and keeps its commits" {
    git -C "$WORK" checkout -q -- work.txt
    git -C "$WORK" rm -q work.txt
    git -C "$WORK" commit -qm "put the work off"
    tip=$(git rev-parse feat_wt/work)
    git config alias.rmwork '!wt remove work --yes'
    run git rmwork
    echo "$output"
    [ "$status" -eq 0 ]
    [ ! -e "$WORK" ]
    [ -e "$CLEAN/.git" ]
    git show-ref --verify refs/heads/feat_wt/clean
    [ "$(git for-each-ref --format='%(objectname)' refs/heads/feat_wt/work)" = "$tip" ]
}

@test "an alias gets the answers of a plain shell" { each_the_same alias; }
@test "a hook gets the answers of a plain shell" { each_the_same hook; }
@test "a rebase's --exec gets the answers of a plain shell" { each_the_same exec; }

@test "a bare repository reached only through GIT_DIR still answers" {
    git clone -q --bare "$HERE/shop" "$HERE/bare.git"
    want=$(cd "$HERE/bare.git" && wt list)
    mkdir "$HERE/elsewhere"
    cd "$HERE/elsewhere"
    run --separate-stderr wt list
    [ "$status" -ne 0 ]
    GIT_DIR="$HERE/bare.git" run --separate-stderr wt list
    [ "$status" -eq 0 ]
    [ "$output" = "$want" ]
    GIT_DIR=../bare.git run --separate-stderr wt list
    [ "$output" = "$want" ]
    want=$(cd "$HERE/bare.git" && wt list --json)
    [ "$(GIT_DIR="$HERE/bare.git" wt list --json)" = "$want" ]
}

@test "outside every repository, a GIT_DIR with a checkout is not where you stand" {
    git -C "$HERE/shop" branch -q feat_wt/done
    mkdir "$HERE/elsewhere"
    cd "$HERE/elsewhere"
    for dir in "$HERE/shop/.git" "$(git -C "$CLEAN" rev-parse --absolute-git-dir)"; do
        GIT_DIR="$dir" run wt sweep --yes --no-fetch
        [ "$status" -ne 0 ]
        [[ $output == *"not a git repository"* ]]
    done
    git -C "$HERE/shop" show-ref --verify refs/heads/feat_wt/done
}

@test "the folder you are in decides, not a GIT_DIR of another repository" {
    git clone -q "$HERE/shop" "$HERE/other"
    git -C "$HERE/other" config core.hooksPath .git/hooks
    (cd "$HERE/other" && wt new feat/clean --no-setup)
    GIT_DIR="$HERE/other/.git" wt remove clean --yes
    [ ! -e "$CLEAN" ]
    [ -e "$HERE/other_wt/feat_wt/clean/.git" ]
}

@test "a folder git cannot read is not taken for one in no repository" {
    mkdir "$HERE/broken"
    echo "gitdir: $HERE/gone" > "$HERE/broken/.git"
    git clone -q --bare "$HERE/shop" "$HERE/bare.git"
    cd "$HERE/broken"
    GIT_DIR="$HERE/bare.git" run --separate-stderr wt list
    [ "$status" -ne 0 ]
    [ -z "$output" ]
}

@test "git still refuses to move a ref while a push is being received" {
    git clone -q --bare "$HERE/shop" "$HERE/bare.git"
    git -C "$HERE/bare.git" config core.hooksPath hooks
    printf '#!/bin/sh\nwt new feat/from-a-hook --no-setup > "%s" 2>&1\nexit 0\n' "$HERE/hook.out" > "$HERE/bare.git/hooks/pre-receive"
    chmod +x "$HERE/bare.git/hooks/pre-receive"
    git push -q "$HERE/bare.git" feat_wt/clean:refs/heads/pushed
    grep -q quarantine "$HERE/hook.out"
    ! git -C "$HERE/bare.git" show-ref feat_wt/from-a-hook
}

@test "what needs no repository runs with a GIT_DIR that names none" {
    cd "$HERE"
    GIT_DIR="$HERE/nothing" run --separate-stderr wt version
    [ "$status" -eq 0 ]
    GIT_DIR="$HERE/nothing" run --separate-stderr wt list
    [ "$status" -ne 0 ]
}

@test "wt sync fixup still refuses when git named another index" {
    GIT_INDEX_FILE="$HERE/other" run wt sync fixup HEAD
    [ "$status" -ne 0 ]
    [[ $output == *"GIT_INDEX_FILE is set"* ]]
}

@test "a script that sources the compatibility functions gets the branch of the worktree it named" {
    printf '#!/bin/bash\n. "%s/../compat/worktree_functions.sh"\nworktree_branch_at "%s" > "%s/branch"\n' \
        "$BATS_TEST_DIRNAME" "$WORK" "$BATS_TEST_TMPDIR" > "$BATS_TEST_TMPDIR/at.sh"
    chmod +x "$BATS_TEST_TMPDIR/at.sh"
    through alias "$BATS_TEST_TMPDIR/at.sh"
    [ "$(cat "$BATS_TEST_TMPDIR/branch")" = feat_wt/work ]
}
