#!/usr/bin/env bats
# A remote's address may carry a token, and a commit's subject may carry an
# escape sequence. Neither reaches what wt prints, in text or --json.

load helpers

TOKEN=sEcReTtOkEn
FIRST="https://me:$TOKEN@host.example/shop.git"
SECOND="https://me:other-$TOKEN@host.example/shop.git"

setup() {
    export PATH="$BATS_TEST_DIRNAME/../bin:$PATH"
    HERE=$(cd "$BATS_TEST_TMPDIR" && pwd -P)
    export WT_ROOTS="$HERE" HERE
    make_repo "$HERE/shop"
    cd "$HERE/shop"
    printf 'conflicts: []\n' > .wt-sync.yaml
    git add -A
    git commit -qm first
    git init -q --bare "$HERE/origin.git"
    git remote add origin "$HERE/origin.git"
    git push -q -u origin main
    git remote set-head origin main
    LINE="$HERE/shop_wt/feat_wt/line"
    wt new feat/low --no-setup 2>/dev/null
    commit_and_push low "low"
    wt new feat/line --no-setup --base feat_wt/low 2>/dev/null
    commit_and_push line "$(printf 'a \033[31mred\033[0m line')"
}

# commit_and_push <work> <subject>
commit_and_push() {
    local dir="$HERE/shop_wt/feat_wt/$1"
    echo "$1" > "$dir/$1.txt"
    git -C "$dir" add -A
    git -C "$dir" commit -qm "$2"
    git -C "$dir" push -q -u origin "feat_wt/$1"
}

# trunk_moves <file>: a commit on trunk, here and on the remote.
trunk_moves() {
    echo "$1" > "$1"
    git add "$1"
    git commit -qm "$1"
    command git push -q origin main
}

# From here on origin's address holds a token. No host answers to it, so a git
# first on the PATH reaches the bare repository in its place; with a file
# "push" there, a push does what that says instead.
address_with_token() {
    local git
    git=$(command -v git)
    mkdir "$HERE/bin"
    cat > "$HERE/bin/git" <<SCRIPT
#!/bin/sh
case " \$* " in
    *" get-url "* | *" config "*) exec "$git" "\$@" ;;
    *" push "*) [ ! -e "$HERE/push" ] || . "$HERE/push" ;;
esac
exec "$git" -c "url.$HERE/origin.git.insteadOf=$FIRST" -c "url.$HERE/origin.git.insteadOf=$SECOND" "\$@"
SCRIPT
    chmod +x "$HERE/bin/git"
    PATH="$HERE/bin:$PATH"
    git config remote.origin.url "$FIRST"
}

# clean <text it must hold> <command>...: neither stdout nor stderr of the
# command holds the token or an escape byte.
clean() {
    local want=$1
    shift
    run "$@"
    echo "$* (exit $status): $output"
    [[ $output == *"$want"* ]]
    [[ $output != *"$TOKEN"* ]]
    [[ $output != *$'\033'* ]]
}

@test "a push, one that fails and one that is refused show no token" {
    address_with_token
    trunk_moves two
    clean "[31mred[0m line" wt sync rebase line --stack --no-push
    clean "nothing pushed" wt sync push line --stack --dry-run

    echo 'exit 1' > "$HERE/push"
    clean "https://host.example/shop.git" wt sync push line --stack --yes
    clean "https://host.example/shop.git" wt sync push line --stack --yes --json
    echo "echo \"error: no answer from $FIRST\" >&2; exit 1" > "$HERE/push"
    clean "no answer from https://host.example/shop.git" wt sync push line --stack --yes
    clean "no answer from https://host.example/shop.git" wt sync push line --stack --yes --json
    rm "$HERE/push"

    git config remote.origin.url "$SECOND"
    clean "with other credentials now" wt sync push line --stack --yes
    clean "with other credentials now" wt sync push line --stack --yes --json

    # The second run records the new address beside the first run's.
    trunk_moves three
    clean "rebased" wt sync rebase line --stack --no-push
    clean "different remote branches or endpoints" wt sync push line --stack --yes
    clean "with other credentials when" wt sync push line --stack --dry-run --json

    git config remote.origin.url "$FIRST"
    clean "dropped the push record" wt sync push line --stack --forget
}

@test "a push that goes through shows no token" {
    address_with_token
    trunk_moves two
    clean "rebased" wt sync rebase line --stack --no-push
    clean "pushed feat_wt/line" wt sync push line --stack --yes
}

@test "an escape in a conflicted file's name does not reach the terminal" {
    local name
    name=$(printf 'a\033[2J.txt')
    echo line > "$LINE/$name"
    git -C "$LINE" add -A
    git -C "$LINE" commit -qm "a file"
    trunk_moves "$name"
    clean "a[2J.txt" wt sync line
    clean "a[2J.txt" wt sync
    clean "a[2J.txt" wt sync rebase line --stack --no-push
}

@test "an escape in a subject or a lock's reason does not reach the terminal" {
    git worktree lock --reason "$(printf 'mine \033[2J')" "$LINE"
    clean "mine [2J" wt remove line --dry-run
    clean "broke the lock on the checkout: mine [2J" wt remove line --force
    git merge -q --ff-only feat_wt/line
    git push -q origin main
    clean "[31mred[0m line" wt sweep --dry-run
    clean 'u001b[31mred' wt sweep --dry-run --json
}
