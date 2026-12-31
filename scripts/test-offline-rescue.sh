#!/usr/bin/env bash
# 只在一次性、断网、真 systemd 的 Linux 沙箱中用小数据运行。不要传正式机文件。
# 参数：救援程序、旧 orynd、新 orynd。三者先在沙箱里备好，不反复拷贝二进制。
set -euo pipefail
umask 077
[[ $# == 3 && $(id -u) == 0 && $(cat /proc/1/comm) == systemd ]]
[[ $(ls /sys/class/net) == lo ]] || { echo '需要只有 lo 的断网沙箱' >&2; exit 1; }
rescue=$(realpath -e "$1"); old=$(realpath -e "$2"); new=$(realpath -e "$3")
work=$(mktemp -d /var/tmp/oryn-drill.XXXXXXXX)
cd "$work"
name=${work##*/}
cpunit=$name.service; upgrade=$name-upgrade.service; writer=$name-writer.service
units=("$cpunit" "$upgrade" "$writer")
cleanup() {
  if mountpoint -q "$work/launcher"; then umount "$work/launcher" || return; fi
  systemctl stop "${units[@]}" >/dev/null 2>&1 || :
  systemctl reset-failed "${units[@]}" >/dev/null 2>&1 || :
  for u in "${units[@]}"; do rm -f -- "/run/systemd/system/$u"; done
  systemctl daemon-reload
  rm -rf -- "$work"
}
trap cleanup EXIT
for cmd in jq curl sqlite3; do command -v "$cmd" >/dev/null; done
url=http://127.0.0.1:17759
oldv=$("$old" --version); newv=$("$new" --version)
[[ $oldv != "$newv" ]]
cat >settings.yaml <<EOF
listen: ["127.0.0.1:17759"]
public_url: "http://localhost:17759"
data_dir: "$work/data"
push: {gateway: {url: ""}}
EOF
for u in "${units[@]}"; do
  cmd='/usr/bin/sleep 3600'
  if [[ $u == "$cpunit" ]]; then cmd="$work/launcher --config $work/settings.yaml"; fi
  printf '[Service]\nType=exec\nExecStart=%s\nRestart=no\n' "$cmd" >"/run/systemd/system/$u"
done
systemctl daemon-reload
launch() {
  printf '#!/bin/bash\nexec %q "$@"\n' "$1" >launcher
  chmod 700 launcher
}
healthy() {
  local end=$((SECONDS+30))
  while (( SECONDS < end )); do
    if curl -fsS --max-time 2 "$url/healthz" 2>/dev/null | jq -e --arg v "$1" '.ok and .version==$v' >/dev/null; then return; fi
    sleep .2
  done
  echo "未就绪：$1" >&2; exit 1
}
# 启动前建立独立的合成历史，走真实旧版 API 读取。
launch "$old"
token=$(./launcher --config settings.yaml admin create-device --name isolated --kind cli 2>init.log)
printf 'Authorization: Bearer %s\n' "$token" >header; unset token
id=T-0189b7ef-c4c8-7a66-948a-769dae100001
sqlite3 -bail data/oryn.db <<EOF
PRAGMA foreign_keys=ON;
INSERT INTO threads(id,title,state,state_changed_at,session_dir,created_at,updated_at,leaf_entry_id) VALUES('$id','offline','idle',100,'offline',100,100,'one');
INSERT INTO entries(thread_id,seq,file,entry_id,type,ts,payload) VALUES('$id',1,'one.jsonl','one','message',100,CAST('{"type":"message","id":"one","message":{"role":"user","content":[{"type":"text","text":"offline-message"}]}}' AS BLOB));
EOF
mkdir data/kept-drill; echo 'offline-file' >data/kept-drill/demo
ln -s demo data/kept-drill/link
schema=$(sqlite3 -readonly -cmd 'pragma foreign_keys=on' data/oryn.db 'select max(version_id) from goose_db_version where is_applied=1')
readback() {
  healthy "$oldv"
  curl -fsS --max-time 4 -H @header "$url/api/v1/threads/$id/entries" | jq -e '.entries|length==1 and (.[0]|tostring|contains("offline-message"))' >/dev/null
  [[ $(cat data/kept-drill/link) == offline-file ]]
  [[ $(sqlite3 -readonly -cmd 'pragma foreign_keys=on' data/oryn.db 'select max(version_id) from goose_db_version where is_applied=1') == "$schema" ]]
}
refuse() {
  local reason=$1; shift
  if "$@" >rejected.log 2>&1; then echo "误放行：$reason"; exit 1; fi
  grep -qF "$reason" rejected.log || { cat rejected.log; exit 1; }
}
systemctl start "$cpunit"; readback; systemctl stop "$cpunit"
for scenario in HOLD_STOPPED PARTIAL ROLLBACK_BLOCKED ROLLBACK_INCOMPLETE INTERRUPTED; do
  snap=$work/$scenario
  jq -n --arg root "$work" --arg b "$snap" --argjson s "$schema" --arg cp "$cpunit" --arg u "$upgrade" --arg w "$writer" \
    '{Backup:$b,Data:($root+"/data"),Files:[($root+"/launcher")],Schema:$s,Units:[$cp,$w],UpgradeUnit:$u,ReserveBytes:1048576}' >config.json
  sum=$("$rescue" backup config.json)
  restore=("$rescue" restore "$snap" "$sum" LOSE-NEW-CONTENT)
  launch "$new"; systemctl start "$cpunit"; healthy "$newv"
  refuse "$cpunit 未确认停净" "${restore[@]}"
  systemctl stop "$cpunit"
  echo "after-$scenario" >data/kept-drill/demo
  sqlite3 -bail -cmd 'pragma foreign_keys=on' data/oryn.db "update threads set title='after-$scenario' where id='$id'"
  case "$scenario" in
    HOLD_STOPPED)
      # 检查新版单独重启；随后模拟重启失败后控制面停在 failed。
      systemctl start "$cpunit"; healthy "$newv"; systemctl stop "$cpunit"; echo '新版再次启动：通过'
      launch /usr/bin/false; systemctl start "$cpunit" || :
      for ((n=0;n<50;n++)); do systemctl is-failed --quiet "$cpunit" && break; sleep .1; done
      systemctl is-failed --quiet "$cpunit"
      refuse 摘要不符 "$rescue" check "$snap" invalid
      jq '.Config.Schema+=1' "$snap/manifest.json" >wrong-schema
      mv "$snap/manifest.json" original
      mv wrong-schema "$snap/manifest.json"
      refuse '旧库应为' "$rescue" restore "$snap" "$(sha256sum "$snap/manifest.json" | cut -d' ' -f1)" LOSE-NEW-CONTENT
      jq '.Config.ReserveBytes=109951162777600' original >"$snap/manifest.json"
      refuse '空间不足' "$rescue" restore "$snap" "$(sha256sum "$snap/manifest.json" | cut -d' ' -f1)" LOSE-NEW-CONTENT
      mv original "$snap/manifest.json"
      mv "$snap/item-000/kept-drill/demo" offline-copy
      refuse 冷备缺失 "${restore[@]}"; mv offline-copy "$snap/item-000/kept-drill/demo"
      printf 'bad-data' >"$snap/item-000/kept-drill/demo"; refuse 冷备缺失 "${restore[@]}"
      echo offline-file >"$snap/item-000/kept-drill/demo"
      [[ ! -e $snap/before-restore ]]
      ;;
    PARTIAL)
      # 控制面仍在服务时上面已拒绝，确认停净后才允许恢复。
      systemctl start "$upgrade"; refuse "$upgrade 未确认停净" "${restore[@]}"; systemctl stop "$upgrade"
      ;;
    ROLLBACK_BLOCKED)
      systemctl start "$writer"; refuse "$writer 未确认停净" "${restore[@]}"; systemctl stop "$writer"
      exec 9<data/oryn.db
      refuse '仍占用数据库' "${restore[@]}"
      exec 9<&-
      ;;
    ROLLBACK_INCOMPLETE)
      # 旧启动文件已换回、数据库仍是新版。
      launch "$old"
      ;;
    INTERRUPTED)
      systemctl start "$upgrade"; systemctl kill --signal=KILL "$upgrade"
      systemctl stop "$upgrade" || :
      # 第二个目标临时做成挂载点，让交换确定返回 EBUSY；不依赖进程调度或系统调用序号。
      mount --bind "$work/launcher" "$work/launcher"
      refuse 'device or resource busy' "${restore[@]}"
      umount "$work/launcher"
      [[ $(cat data/kept-drill/demo) == offline-file && $(cat "$snap/before-restore/item-000/kept-drill/demo") == "after-$scenario" ]]
      ;;
  esac
  "$rescue" check "$snap" "$sum"
  "${restore[@]}"; "${restore[@]}"
  [[ $(cat "$snap/before-restore/item-000/kept-drill/demo") == "after-$scenario" ]]
  [[ $(sqlite3 -readonly -cmd 'pragma foreign_keys=on' "$snap/before-restore/item-000/oryn.db" "select title from threads where id='$id'") == "after-$scenario" ]]
  systemctl start "$cpunit"; readback; systemctl stop "$cpunit"
  echo '恢复后的新写入' > data/kept-drill/demo
  refuse '有新内容' "${restore[@]}"
  [[ $(cat data/kept-drill/demo) == 恢复后的新写入 ]]
  echo offline-file > data/kept-drill/demo
  echo "$scenario：$oldv 健康，旧对话、旧文件、新数据另存均通过"
done
