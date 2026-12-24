#!/bin/bash
# last.sh：看冒烟最近一遍的要点
tail -${1:-1} ~/orb-backup/round4/results/${RUN:-smoke}/verdict.jsonl | jq -c 'del(."负载",."留证",."at",."tid",."原文",."库",."请求",."artifact")' | sed 's/执行「发布或更新发布[^」]*」 这次改动碰到了要你把关的设置。 //; s/ 请求 PUT.*详情"/"/' | cut -c1-900
