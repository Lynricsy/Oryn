#!/usr/bin/env bash
# 仅演练机：用 systemd 外部行为触发真实升级器的失败分支。每例先还原合成环境，重新签收计划。
# 在另一台管理机上保管的批准摘要必须与指定计划一致；当前机只允许运行显式标为演练的服务。
set -euo pipefail
umask 077
[[ $# == 4 && $(id -u) == 0 ]] || { echo '参数：场景 计划 计划摘要 文本确认' >&2; exit 1; }
scenario=$1 plan=$2 digest=$3
[[ $4 == ISOLATED-DRILL && -f /run/oryn-disposable-guest && $(cat /run/oryn-disposable-guest) == "$(cat /proc/sys/kernel/random/boot_id)" ]]
[[ $(sha256sum "$plan" | cut -d' ' -f1) == "$digest" ]]
case $scenario in HOLD_STOPPED|HOLD_BLOCKED|PARTIAL|ROLLBACK_BLOCKED|ROLLBACK_INCOMPLETE|INTERRUPTED|ROLLED_BACK|UPGRADED) ;; *) exit 2;; esac
read_field() { jq -er "$1" "$plan"; }
cpunit=$(read_field '.ControlUnit'); up=$(read_field '.Cold.UpgradeUnit'); provider=$(read_field '.ProviderUnits[0]')
for unit in "$up" "$cpunit" "$provider"; do
  [[ $unit =~ ^oryn-drill-[a-zA-Z0-9_-]+\.service$ ]]
done
run=$(read_field '.RunDir'); backup=$(read_field '.Cold.Backup'); data=$(read_field '.Cold.Data')
[[ ! -e $run && ! -e $backup && -d $data ]]
[[ $(systemctl show "$up" -p ActiveState --value) == inactive ]]
execstart=$(systemctl show "$up" -p ExecStart --value)
[[ $execstart == *" upgrade $plan $digest START-APPROVED"* ]]
# ExecStartPre 只影响下一次启动，不停用当前健康的旧版；不向升级器添加任何测试开关。
patches=()
fail_next_start() {
  local d=/run/systemd/system/$1.d
  mkdir -p "$d"
  local file=$d/99-oryn-drill.conf
  [[ ! -e $file ]]
  patches+=("$file")
  {
    printf '[Service]\n'
    if [[ $scenario == HOLD_BLOCKED ]]; then printf 'ExecStartPre=/usr/bin/sleep 8\n'; fi
    printf 'ExecStartPre=/usr/bin/false\nRestart=no\n'
  } >"$file"
  systemctl daemon-reload
}
cleanup() {
  if [[ ${paused:-} == yes ]]; then systemctl kill --kill-whom=main --signal=CONT "$up" || :; fi
  if ((${#patches[@]})); then rm -f -- "${patches[@]}"; systemctl daemon-reload; fi
  if [[ -n ${blocker:-} ]]; then systemctl stop "$blocker" || :; fi
  if [[ -n ${mounted:-} ]]; then umount "$mounted"; fi
}
trap cleanup EXIT
case $scenario in
  HOLD_STOPPED|HOLD_BLOCKED) fail_next_start "$cpunit";;
  PARTIAL) fail_next_start "$provider";;
  ROLLBACK_INCOMPLETE|ROLLED_BACK)
    # 文件内容、权限和磁盘身份不变，交换时内核拒绝替换挂载点。
    target=$(read_field '.Files[-1].Next')
    [[ -f $target && ! -L $target ]]
    if mountpoint -q "$target"; then exit 1; fi
    mount --bind "$target" "$target"; mounted=$target
    if [[ $scenario == ROLLBACK_INCOMPLETE ]]; then fail_next_start "$cpunit"; fi
    ;;
esac
systemctl start --no-block "$up"
end=$((SECONDS+2400))
while ((SECONDS < end)); do
  if [[ -z ${blocker:-} && -s $backup/manifest.json && -d $run/trial ]] &&
    { [[ $scenario == ROLLBACK_BLOCKED ]] ||
      [[ $scenario == HOLD_BLOCKED && -s $run/hold.json && $(systemctl show "$cpunit" -p SubState --value) == start-pre ]]; }; then
    # 分别在试迁移和越界后第二次启动时占库，后者必须先有另存回执。
    paused=yes
    systemctl kill --kill-whom=main --signal=STOP "$up"
    [[ ! -e $run/result.json ]]
    if [[ $scenario == ROLLBACK_BLOCKED ]]; then
      [[ -z $(find "$run" -maxdepth 1 -name '*-crossing.json' -print -quit) ]]
    fi
    blocker="oryn-drill-holder-$$.service"
    systemd-run --quiet --unit="$blocker" --property=Type=exec /usr/bin/bash -ec 'exec 9<"$1"; exec sleep 3600' bash "$data/oryn.db"
    pid=$(systemctl show "$blocker" -p MainPID --value)
    for ((i=0;i<50;i++)); do
      if [[ /proc/$pid/fd/9 -ef $data/oryn.db ]]; then break; fi
      sleep .1
    done
    [[ /proc/$pid/fd/9 -ef $data/oryn.db ]]
    systemctl kill --kill-whom=main --signal=CONT "$up"; paused=no
  fi
  if [[ $scenario == INTERRUPTED && -s $backup/manifest.json && -d $run/trial ]]; then
    [[ ! -e $run/result.json && -z $(find "$run" -maxdepth 1 -name '*-crossing.json' -print -quit) ]]
    systemctl kill --kill-whom=main --signal=KILL "$up"
    # 要求确实中断在留有验证过的冷备、尚未完成动作的现场。
    break
  fi
  if [[ -s $run/result.json ]]; then break; fi
  state=$(systemctl show "$up" -p ActiveState --value)
  if [[ $state == failed ]]; then break; fi
  sleep .2
done
while ((SECONDS < end)); do
  state=$(systemctl show "$up" -p ActiveState --value)
  if [[ $state == inactive || $state == failed ]]; then break; fi
  sleep 1
done
((SECONDS < end)) || { echo '升级单元未结束，须人工核实' >&2; exit 1; }
if [[ $scenario == INTERRUPTED ]]; then
  [[ $state == failed && -s $backup/manifest.json && ! -e $run/result.json ]]
  [[ $(systemctl show "$up" -p ExecMainStatus --value) == 9 ]]
else
  jq -e --arg expected "$scenario" '.Step==$expected' "$run/result.json" >/dev/null
  if [[ $scenario == HOLD_BLOCKED ]]; then
    [[ -s $run/hold.json && -n ${blocker:-} && /proc/$pid/fd/9 -ef $data/oryn.db ]]
    jq -e --argjson pid "$pid" '(.Proof.Holders|index($pid))!=null and (.Proof.Unconfirmed|length)>0' "$run/result.json" >/dev/null
    [[ $(systemctl show "$up" -p ExecMainStatus --value) == 21 ]]
    nft list table inet oryn_upgrade_gate >/dev/null
  elif [[ $scenario == HOLD_STOPPED ]]; then
    jq -e '(.Proof.Confirmed|length)>0 and (.Proof.Unconfirmed|length)==0' "$run/result.json" >/dev/null
    [[ $(systemctl show "$up" -p ExecMainStatus --value) == 20 ]]
    nft list table inet oryn_upgrade_gate >/dev/null
  fi
fi
printf '真实升级单元现场：%s。此命令不会自动批准或执行恢复。\n' "$scenario"
