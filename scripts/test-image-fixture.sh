#!/usr/bin/env bash

make_core_image_fixture() {
  write_image_fixture "$1" whoami loop mail context
}

make_test_image_fixture() {
  write_image_fixture "$1" whoami loop mail context status schedule image-creator tasks
  mkdir -p "$1/skills/tasks/scripts"
  printf '%s\n' '#!/bin/sh' 'exec ttasks "$@"' >"$1/skills/tasks/scripts/tasks.sh"
  chmod 0700 "$1/skills/tasks/scripts/tasks.sh"
}

write_image_fixture() {
  local target="$1"
  shift
  rm -rf -- "$target"
  mkdir -p "$target/skills/loop/scripts"
  local skill
  for skill; do
    mkdir -p "$target/skills/$skill"
    printf '%s\n' '---' "name: $skill" "description: Test $skill capability." '---' >"$target/skills/$skill/SKILL.md"
  done
  cat >"$target/skills/loop/scripts/loop.sh" <<'SH'
#!/bin/sh
[ "$1" = done ] || exit 2
idle=false
if [ "$#" -ne 1 ]; then
  [ "$#" -eq 2 ] && [ "$2" = --idle ] || exit 2
  idle=true
fi
exec curl -q -fsS --noproxy '*' --unix-socket "${TARIBOY_TOOLS_SOCKET:?}" \
  -H 'Content-Type: application/json' -d "{\"idle\":$idle}" http://localhost/tools/loop/done
SH
  chmod 0700 "$target/skills/loop/scripts/loop.sh"
  printf '%s\n' 'Finish the iteration by calling i-am-done.' >"$target/skills/loop/finish.md"
  cat >"$target/Tariboyfile.yaml" <<'YAML'
schema_version: 2
capabilities:
YAML
  printf '  - name: %s\n' "$@" >>"$target/Tariboyfile.yaml"
  echo 'skills:' >>"$target/Tariboyfile.yaml"
  printf '  - dir: ./skills/%s\n' "$@" >>"$target/Tariboyfile.yaml"
  cat >>"$target/Tariboyfile.yaml" <<'YAML'
prompts:
  - runtime: identity
  - runtime: user-prompt
  - file: ./skills/loop/finish.md
YAML
}
