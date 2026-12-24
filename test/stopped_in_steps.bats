#!/usr/bin/env bats
# A run killed outright while it runs its deferred steps: what it still had to
# do is on disk, so wt sync steps finishes it and undo takes it back.

load helpers
bats_require_minimum_version 1.5.0

setup() {
    export PATH="$BATS_TEST_DIRNAME/../bin:$PATH"
    HERE=$(cd "$BATS_TEST_TMPDIR" && pwd -P)
    git init -q --bare "$HERE/origin.git"
    make_repo "$HERE/shop"
    cd "$HERE/shop"
    # first commits its output; second kills the wt that runs it while the
    # file kill is there.
    cat > .wt-sync.yaml <<YAML
defer:
  - run: cat version.txt > made.txt
    paths: [version.txt]
    commit: "chore: make made.txt"
  - run: echo ran >> "$HERE/second"; if [ -e "$HERE/kill" ]; then kill -9 \$PPID; sleep 5; fi
    paths: [version.txt]
YAML
    echo 1 > version.txt
    echo 1 > made.txt
    git add -A
    git commit -qm first
    git remote add origin "$HERE/origin.git"
    git push -q -u origin main
    WORK="$HERE/shop_wt/feat_wt/work"
    git worktree add -q -b feat_wt/work "$WORK" main
    echo mine > "$WORK/mine.txt"
    git -C "$WORK" add mine.txt
    git -C "$WORK" commit -qm mine
    FOUND=$(git -C "$WORK" rev-parse HEAD)
    echo 2 > version.txt
    git commit -qam "trunk moves"
    git push -q origin main
    touch "$HERE/kill"
    run wt sync rebase work --no-push
    [ "$status" -ne 0 ]
    rm "$HERE/kill"
    # A killed run's lock holds for half an hour: past that.
    rm "$(git -C "$WORK" rev-parse --absolute-git-dir)/wt-sync.lock"
    # What the kill left: rebased, the first step's output committed.
    [ "$(git -C "$WORK" log --format=%s -3)" = "$(printf 'chore: make made.txt\nmine\ntrunk moves')" ]
}

@test "a run killed in a step: wt sync steps runs what is left, and only that" {
    run wt sync steps work --no-push
    echo "$output"
    [ "$status" -eq 0 ]
    [ "$(wc -l < "$HERE/second" | tr -d ' ')" = 2 ]
    [ "$(git -C "$WORK" log --format=%s | grep -c 'make made.txt')" = 1 ]
    run wt sync steps work --no-push
    [ "$status" -ne 0 ]
    [[ "$output" == *"nothing is owed"* ]]
}

@test "a run killed in a step: undo puts the branch back, and nothing is owed" {
    run wt sync undo work
    echo "$output"
    [ "$status" -eq 0 ]
    [ "$(git -C "$WORK" rev-parse HEAD)" = "$FOUND" ]
    run wt sync steps work --no-push
    [ "$status" -ne 0 ]
    [[ "$output" == *"nothing is owed"* ]]
}
