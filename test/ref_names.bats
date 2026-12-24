#!/usr/bin/env bats
# Refs that share a short name. git reads origin/main or a branch's name among
# the tags first, then the local branches, so whatever wt hands it by a short
# name can be another commit. Each test runs one command in two copies of a
# repository: plain, and one where tags and a local branch have those names and
# point at a decoy. Both must print, and leave, the same.

load helpers
bats_require_minimum_version 1.5.0

setup() {
    export PATH="$BATS_TEST_DIRNAME/../bin:$PATH"
    # One time for every commit, so that both copies hold the same ids.
    export GIT_AUTHOR_DATE="2026-01-02T03:04:05Z" GIT_COMMITTER_DATE="2026-01-02T03:04:05Z"
    HERE=$(cd "$BATS_TEST_TMPDIR" && pwd -P)
    build plain
    build shared
    share_names
    trunk_moves plain
    trunk_moves shared
}

commit_in() { # <dir> <message> <file> <content>
    printf '%s\n' "$4" > "$1/$3"
    git -C "$1" add "$3"
    git -C "$1" commit -qm "$2"
}

# build <copy>: low, with high on top of it, alone, and top, a line over the
# layer branches one and two; trunk has moved on under all of them.
build() {
    local root="$HERE/$1" name
    mkdir "$root"
    git init -q --bare "$root/origin.git"
    make_repo "$root/shop"
    cd "$root/shop"
    cat > .wt-sync.yaml <<'YAML'
conflicts:
  - paths: [version.txt]
    strategy: owned-line
    line: '^\d'
    rule: max-plus-patch
  - paths: [made.txt]
    strategy: script
    run: scripts/make.sh
each_commit:
  - run: git log -1 --format=%s >> "$(git rev-parse --path-format=absolute --git-common-dir)/checks"
    paths: ["*.txt"]
defer:
  - run: echo real >> "$(git rev-parse --path-format=absolute --git-common-dir)/steps"
    paths: [version.txt]
YAML
    mkdir scripts
    printf '#!/bin/sh\n' > scripts/make.sh
    chmod +x scripts/make.sh
    git add -A
    commit_in . first version.txt 1.0.0
    git remote add origin "$root/origin.git"
    git push -q -u origin main

    for name in low alone; do
        git worktree add -q -b "feat_wt/$name" "$root/shop_wt/feat_wt/$name" main
        commit_in "$root/shop_wt/feat_wt/$name" "$name" "$name.txt" "$name"
    done
    commit_in "$root/shop_wt/feat_wt/low" "low: version" version.txt 1.0.1
    git worktree add -q -b feat_wt/high "$root/shop_wt/feat_wt/high" feat_wt/low
    commit_in "$root/shop_wt/feat_wt/high" high high.txt high
    git worktree add -q -b feat_wt/top "$root/shop_wt/feat_wt/top" main
    for name in one two; do
        commit_in "$root/shop_wt/feat_wt/top" "$name" "$name.txt" "$name"
        git branch "$name" feat_wt/top
    done
    commit_in "$root/shop_wt/feat_wt/top" top top.txt top

    commit_in . "trunk moves" version.txt 1.0.1
    git push -q origin main
}

# share_names gives the shared copy a tag named as each ref wt reads, here and
# on origin, and a local branch named origin/main: all at a commit of no
# branch's history, whose declaration names another step and lacks the script.
share_names() {
    cd "$HERE/shared/shop"
    git checkout -q --orphan decoy
    git rm -rq --cached scripts
    rm -r scripts
    printf 'defer:\n  - run: echo decoy >> "$(git rev-parse --path-format=absolute --git-common-dir)/steps"\n' > .wt-sync.yaml
    git add .wt-sync.yaml
    commit_in . decoy version.txt 9.9.9
    git checkout -q main
    local name
    for name in origin/main main one two {,origin/}feat_wt/{low,high,alone,top}; do
        git tag "$name" decoy
    done
    git update-ref refs/heads/origin/main refs/heads/decoy
    git branch -q -D decoy
    git push -q origin refs/tags/main
}

# trunk_moves <copy>: origin's main moves on, which only a fetch brings here.
trunk_moves() {
    git clone -q "$HERE/$1/origin.git" "$HERE/$1/another"
    git -C "$HERE/$1/another" config user.name T
    git -C "$HERE/$1/another" config user.email t@example.com
    git -C "$HERE/$1/another" config commit.gpgsign false
    commit_in "$HERE/$1/another" "trunk moves again" version.txt 1.0.2
    git -C "$HERE/$1/another" push -q origin refs/heads/main:refs/heads/main
}

# state <copy>: the tips of the branches both copies have, and what ran.
state() {
    git -C "$HERE/$1/shop" for-each-ref --format='%(refname) %(objectname)' refs/heads refs/remotes | grep -v '^refs/heads/origin/main '
    tail -n +1 "$HERE/$1/shop/.git/checks" "$HERE/$1/shop/.git/steps" 2>/dev/null | sed "s|$HERE/$1/||"
}

# in_copy <copy> <command>...: what it prints, with the copy's own place, times
# and tokens left out. It fails when the command does.
in_copy() (
    set -o pipefail
    copy=$1
    shift
    cd "$HERE/$copy/shop"
    "$@" 2>&1 | grep -vE '^ +(⏱|slowest:|[0-9.]+m?s  (check|step) )' |
        sed -E "s|$HERE/$copy/||g; s/ [0-9.]+m?s$/ TIME/; s/[0-9]{4}-[0-9]{2}-[0-9]{2}[T ][0-9:]{5,8}(Z|[+-][0-9:]{5,6})?/DATE/g; s/[0-9]{19}/EPOCH/g; s/(\"token\": )\"[^\"]*\"/\1\"TOKEN\"/"
)

# same <command>...: it goes through in both copies, and prints and leaves the
# same. The output is left in $output.
same() {
    local other
    output=$(in_copy plain "$@")
    other=$(in_copy shared "$@")
    diff <(printf '%s\n' "$output") <(printf '%s\n' "$other")
    diff <(state plain) <(state shared)
}

@test "ref names: the look, of every worktree and of one" {
    same wt sync
    [[ "$output" == *high* ]]
    [ "$(git -C "$HERE/shared/shop" rev-parse refs/remotes/origin/main)" = "$(git -C "$HERE/shared/origin.git" rev-parse refs/heads/main)" ]
    same wt sync --json
    [ "$(jq -r '.worktrees[] | select(.branch == "feat_wt/high").stack[0].branch' <<< "$output")" = feat_wt/low ]
    same wt sync high
    same wt sync top --stack
    same wt sync top --stack --json
    same wt sync top --stack --autosquash
    same wt sync top --stack --layer 'on*'
    same wt sync doctor
}

@test "ref names: status and the plan of wt up" {
    same wt status low
    [[ "$output" == *"1 behind · 2 ahead of origin/main"* ]]
    same wt status high --json
    [ "$(jq -r '.worktree.behind, .worktree.ahead, .stack[0].branch' <<< "$output")" = $'1\n3\nfeat_wt/low' ]
}

@test "ref names: a run moves the stack, and checks and steps are trunk's" {
    same wt sync rebase high
    [ "$(git -C "$HERE/shared/shop" rev-parse refs/heads/feat_wt/low~2)" = "$(git -C "$HERE/shared/origin.git" rev-parse refs/heads/main)" ]
    [ "$(sort -u "$HERE/shared/shop/.git/steps")" = real ]
}

@test "ref names: a line moves with its layers" {
    same wt sync rebase top --stack
    [ "$(git -C "$HERE/shared/shop" rev-parse refs/heads/one~1)" = "$(git -C "$HERE/shared/origin.git" rev-parse refs/heads/main)" ]
}

@test "ref names: a line moves with the one layer a pattern names" {
    same wt sync rebase top --stack --layer 'on*'
    [ "$(git -C "$HERE/shared/shop" rev-parse refs/heads/one~1)" = "$(git -C "$HERE/shared/origin.git" rev-parse refs/heads/main)" ]
}

@test "ref names: a commit of a line is edited, and what follows it checked" {
    for copy in plain shared; do
        printf 'two again\n' > "$HERE/$copy/shop_wt/feat_wt/top/two.txt"
        git -C "$HERE/$copy/shop_wt/feat_wt/top" add two.txt
    done
    edit() { (cd ../shop_wt/feat_wt/top && wt sync fixup "$(git rev-parse HEAD~1)"); }
    same edit
    same wt sync top --stack --autosquash
    same wt sync rebase top --stack --autosquash
    [ "$(git -C "$HERE/shared/shop" show refs/heads/one:one.txt refs/heads/two:two.txt)" = $'one\ntwo again' ]
    [ -z "$(git -C "$HERE/shared/shop" log --format=%s --grep='^fixup!' refs/remotes/origin/main..refs/heads/feat_wt/top)" ]
    [ "$(cat "$HERE/shared/shop/.git/checks")" = $'two\ntop' ]
}

@test "ref names: a run stopped to edit a commit checks it and what follows" {
    amend() {
        cd ../shop_wt/feat_wt/top
        printf 'two again\n' > two.txt
        git add two.txt
        git commit --amend --no-edit
    }
    stop() {
        wt sync rebase top --stack --edit "$(git rev-parse refs/heads/two)" || [ "$?" -eq 1 ]
    }
    same stop
    same amend
    same wt sync resume top
    [ "$(cat "$HERE/shared/shop/.git/checks")" = $'two\ntop' ]
}

@test "ref names: the push of an --unrecorded stack needs the trunk it was cut from" {
    cd "$HERE/shared/shop"
    git tag refs/remotes/origin/main refs/heads/one
    git update-ref -d refs/remotes/origin/main
    run wt sync push top --stack --unrecorded --yes
    [ "$status" -ne 0 ]
    [[ "$output" == *"origin/main cannot be read"* ]]
    run git -C "$HERE/shared/origin.git" rev-parse --verify --quiet refs/heads/two
    [ "$status" -ne 0 ]
}

@test "ref names: a part of a commit is moved" {
    for copy in plain shared; do
        printf 'left\n' > "$HERE/$copy/shop_wt/feat_wt/top/left.txt"
        git -C "$HERE/$copy/shop_wt/feat_wt/top" add left.txt
        commit_in "$HERE/$copy/shop_wt/feat_wt/top" both right.txt right
    done
    same wt sync move top right.txt --from both --into two
    [[ "$(git -C "$HERE/shared/shop" log -1 --format=%s refs/heads/feat_wt/top)" == "move!"* ]]
}

@test "ref names: a pushed branch gets its upstream" {
    same wt sync rebase alone --push
    [ "$(git -C "$HERE/shared/shop" for-each-ref --format='%(upstream)' refs/heads/feat_wt/alone)" = refs/remotes/origin/feat_wt/alone ]
}

@test "ref names: the command wt gives for the branch above names the branch below" {
    local next
    cd "$HERE/shared/shop"
    run wt sync rebase low --onto refs/heads/feat_wt/alone
    [ "$status" -eq 0 ]
    next=$(sed -nE 's/^.*(wt sync rebase high --onto .*)$/\1/p' <<< "$output")
    run bash -c "$next"
    [ "$status" -eq 0 ]
    [ "$(git rev-parse refs/heads/feat_wt/high~1)" = "$(git rev-parse refs/heads/feat_wt/low)" ]
}

@test "ref names: a tag in the place of a trunk that is not here runs nothing" {
    cd "$HERE/shared/shop"
    git tag refs/remotes/origin/main refs/tags/main
    git update-ref -d refs/remotes/origin/main
    for command in "sync rebase high --no-fetch" "sync high --no-fetch" "up high --no-fetch"; do
        run wt $command
        [ "$status" -ne 0 ]
        [[ "$output" == *"origin/main is not known here"* ]]
    done
    [ ! -e .git/steps ]
    git tag refs/heads/main refs/tags/main
    git checkout -q --detach
    git update-ref -d refs/heads/main
    before=$(state shared)
    cd "$HERE/shared/shop_wt/feat_wt/top"
    printf 'more\n' >> two.txt
    git add two.txt
    for command in "sync move top two.txt --from two --into one" "sync fixup two"; do
        run wt $command
        [ "$status" -ne 0 ]
        [[ "$output" == *"trunk is not here"* ]]
    done
    [ "$(state shared)" = "$before" ]
}

@test "ref names: the keeper" {
    mkdir "$HERE/bin"
    printf '#!/bin/sh\necho "[]"\n' > "$HERE/bin/claude"
    chmod +x "$HERE/bin/claude"
    PATH="$HERE/bin:$PATH" same wt sync keep once
    [ "$(sort -u "$HERE/shared/shop/.git/steps")" = real ]
}

# base_of <copy> <branch>: the commit a new branch was cut from.
base_of() { git -C "$HERE/$1/shop" rev-parse "refs/heads/$2"; }

@test "ref names: a new branch is cut from the branch --base names" {
    local shop="$HERE/shared/shop"
    same wt new fix/from-trunk --base origin/main --no-setup
    [ "$(base_of shared fix_wt/from-trunk)" = "$(git -C "$shop" rev-parse refs/remotes/origin/main)" ]
    same wt new fix/from-low --base feat_wt/low --no-setup
    [ "$(base_of shared fix_wt/from-low)" = "$(git -C "$shop" rev-parse refs/heads/feat_wt/low)" ]
    same wt new fix/above-low --base feat_wt/low~1 --no-setup
    [ "$(base_of shared fix_wt/above-low)" = "$(git -C "$shop" rev-parse refs/heads/feat_wt/low~1)" ]
    same wt new fix/before-trunk --base origin/main~1 --no-setup
    [ "$(base_of shared fix_wt/before-trunk)" = "$(git -C "$shop" rev-parse refs/remotes/origin/main~1)" ]
    same wt new fix/planned --base origin/main --no-setup --dry-run --json
    [ "$(jq -r .baseCommit <<< "$output")" = "$(git -C "$shop" rev-parse refs/remotes/origin/main)" ]
    same wt new fix/from-json --base feat_wt/low --no-setup --json
    [ "$(base_of shared fix_wt/from-json)" = "$(git -C "$shop" rev-parse refs/heads/feat_wt/low)" ]
}

@test "ref names: a base that is no commit is refused, and nothing is made" {
    cd "$HERE/shared/shop"
    for base in -x --detach ^main nowhere nowhere~1 origin/nowhere refs/heads/nowhere; do
        run wt new fix/nothing "--base=$base" --no-setup
        [ "$status" -ne 0 ]
        [[ "$output" == *"\"$base\" is not a commit here"* ]]
        run wt new fix/nothing "--base=$base" --no-setup --dry-run --json
        [ "$(jq -r '.problems[].code' <<< "$output")" = baseMissing ]
    done
    mkdir -p bin/worktree
    printf 'main_branch = "gone"\n' > bin/worktree/worktree.toml
    run wt new fix/nothing --no-setup --no-fetch
    [ "$status" -ne 0 ]
    [[ "$output" == *'"gone" is not a commit here'* ]]
    [ ! -e ../shop_wt/fix_wt ]
    run git rev-parse --verify --quiet refs/heads/fix_wt/nothing
    [ "$status" -ne 0 ]
}

@test "ref names: a branch named like an option syncs, and so do the others" {
    cd "$HERE/shared/shop"
    git worktree add -q --detach ../shop_wt/feat_wt/odd refs/heads/main~1
    git update-ref refs/heads/-x refs/heads/main~1
    git -C ../shop_wt/feat_wt/odd symbolic-ref HEAD refs/heads/-x
    commit_in ../shop_wt/feat_wt/odd odd odd.txt odd
    run wt status odd
    [[ "$output" == *"conflict-free"* ]]
    run wt sync rebase --yes
    [ "$status" -eq 0 ]
    for branch in -x feat_wt/{low,high,alone,top}; do
        git merge-base --is-ancestor refs/remotes/origin/main "refs/heads/$branch"
    done
}
