#!/usr/bin/env bash

make_test_image_fixture() {
  local target="$1"
  rm -rf -- "$target"
  mkdir -p "$target/skills/loop/scripts" "$target/skills/tasks/scripts"
  local skill
  for skill in whoami loop mail context status schedule image-creator tasks; do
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
  printf '%s\n' '#!/bin/sh' 'exec ttasks "$@"' >"$target/skills/tasks/scripts/tasks.sh"
  chmod 0700 "$target/skills/loop/scripts/loop.sh" "$target/skills/tasks/scripts/tasks.sh"
  printf '%s\n' 'Finish the iteration by calling i-am-done.' >"$target/skills/loop/finish.md"
  cat >"$target/Tariboyfile.yaml" <<'YAML'
schema_version: 2
plugins:
  - name: whoami
  - name: loop
  - name: mail
  - name: context
  - name: status
  - name: schedule
  - name: image-creator
  - name: tasks
skills:
  - dir: ./skills/whoami
  - dir: ./skills/loop
  - dir: ./skills/mail
  - dir: ./skills/context
  - dir: ./skills/status
  - dir: ./skills/schedule
  - dir: ./skills/image-creator
  - dir: ./skills/tasks
prompts:
  - runtime: identity
  - runtime: user-prompt
  - file: ./skills/loop/finish.md
YAML
}
