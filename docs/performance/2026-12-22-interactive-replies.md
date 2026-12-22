# 交互插图与流式文字验收

同一台 Apple M2、macOS 27.3，基线为 `8ae8e34`，候选为本次交互回复改动。用相同的消息分别喂给两版的生产构建。旧版把 JSX 显示为代码，新版展示可操作的图。只有纯文字一组的工作相同。各表时间单位为 ms，内存单位为十进制 MB。

## 浏览器

测试页挂载实际的 Transcript、Markdown、Pinia 和语言包。流式消息从会话预览过渡到持久消息。用 `packages/intelligent-ui/tests/examples` 下的三个样本检查窄屏、深浅主题、点击和键盘联动。另用第二个本机 HTTP 来源检查普通图片、SVG 内嵌图片和加载失败占位。

- KV Cache 每次追加一个字符。滑块出现后立即聚焦、改为 4 并打开缓存。后续 211 次追加和落库都保留同一个输入框、焦点、数值、75% 的结果及纵坐标。每帧追加十个字符时，22 次后续追加也保持原位。修复前自动跟随曾移动约 54 px。
- 文字每七帧追加一批 19 个汉字和标点，连续 12 批。最终版只提交 12 次正文，渐显通过 CSS 自定义高亮绘制，已显示文字的位置不变。逐帧更改 Markdown 的中间方案需要约 60 次正文更新，已移除。减少动态效果或无高亮 API 时正文直接呈现。
- 在 21,591 B 的已有 Markdown 末尾继续追加 25 批短文字。每轮剔除首批后采 168 个帧间隔。新版首次 P95 为 22.8，3 次超过 25。按旧、新、新、旧交替复测，四轮帧间隔 P50 均为 16.7，P95 依次为 17.8、17.9、17.8、17.7，四轮均无超过 25 的间隔。这里测量的是浏览器动画帧回调间距，不能推断所有设备的实际显示帧率。

## 组件开销

Node 26.7、V8 14.6、jsdom 27.4。每个负载独立进程，预热两轮，测十轮（历史 20 条测十六轮）。每轮从挂载或首次追加计到 Vue 和事件队列更新完成，记录进程 CPU、V8 累计分配差值、两次 GC 后的挂载堆和进程峰值 RSS。jsdom 没有排版和绘制，渐显的成本见上面的浏览器测量。

| 输入 | 版本 | 墙钟 P50/P95 | CPU P50 | 分配 P50 | GC 后堆 P50 | 峰值 RSS |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 30,000 B 纯文，80 次 | 旧 | 475 / 602 | 621 | 381 | 81.8 | 237 |
| | 新 | 459 / 642 | 611 | 377 | 81.3 | 236 |
| 16,205 B 混排，80 次 | 旧 | 292 / 318 | 368 | 335 | 68.1 | 213 |
| | 新 | 219 / 297 | 296 | 177 | 67.4 | 213 |
| 20 条历史 | 旧 | 130 / 140 | 220 | 151 | 105.6 | 252 |
| | 新 | 82 / 93 | 144 | 64 | 85.8 | 237 |
| 60 条历史 | 旧 | 336 / 664 | 545 | 446 | 222.9 | 417 |
| | 新 | 204 / 211 | 370 | 176 | 163.9 | 342 |

纯文单次追加的 P95 从 11.32 变为 11.07，整轮 P95 上升（十轮中的最大值）。混排有 40 次 JSX 追加。每轮另做 80 次滑块输入，800 次从事件分发到 nextTick 的 P50/P95 为 0.54/0.82。60 条历史卸载后，首末四分之一批次 GC 活跃堆中位数分别为旧版 131.1 → 133.5、新版 102.4 → 104.3。两者都略有增长，不能据此判断长期内存趋势。

## Host 请求开销

Go 1.26.4、GOWORK=off、GOMAXPROCS=8、GOGC=100，使用相同的 Core 31be9f78b91c。本地回环模型，从提交到 Run 结束。按旧、新、新、旧、旧、新各跑 20 轮，短场景连续提交 check、返回 done。长场景用 227 张合成图片和混合正文，另补一批固定到原版 2,354,456 B 正文。CPU 与分配为每 20 轮合计中位数。峰值 RSS 包括最后完整校验，不含独立接收进程。

| 输入 | 版本 | 墙钟 P50/P95 | CPU | 分配 | GC 后堆 | 峰值 RSS |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 短请求 | 旧 | 7.01 / 7.48 | 201 | 41.3 | 3.83 | 41.2 |
| | 新 | 8.21 / 10.05 | 241 | 46.1 | 3.86 | 40.9 |
| 900k 自动校准 | 旧 | 168.26 / 181.12 | 1162 | 618.5 | 49.37 | 368.6 |
| | 新 | 172.49 / 182.71 | 1227 | 622.9 | 57.75 | 373.3 |
| 900k 固定旧版正文 | 新 | 169.78 / 174.55 | 1191 | 621.2 | 49.36 | 392.5 |

公共说明增加 3,357 B，固定正文时首次 HTTP 请求增加 3,520 B。短请求新增分配采样主要在 JSON 和 SQLite 路径，字符串拼接自身每 20 轮约 0.16 MB。每 5 轮 GC 后，短请求堆从 3.75 到 3.83、从 3.71 到 3.86。长请求自动校准时，前五轮和末五轮墙钟中位数为旧版 168.27 → 167.86、新版 172.11 → 171.97。没有测真实模型推理、网络延迟或供应商缓存命中率。

仓库内的回归测试与长场景命令如下。SEED 由 `scripts/generate-performance-seed.py --output` 生成，OUT 为各批独立目录。

```sh
pnpm exec vitest run packages/intelligent-ui apps/web/src/composables/useReplyText.test.ts apps/web/src/composables/useTranscriptScroll.test.ts apps/web/src/lib/reply-image.test.ts
export GOWORK=off GOMAXPROCS=8 GOGC=100
go test -tags=astral_prepared_execution -c -o "$OUT/host.test" ./internal/harness
cd internal/harness
ASTRAL_SUCCESS_SCALED_HOST=900k ASTRAL_SUCCESS_SCALED_HOST_MODE=prompt \
ASTRAL_SUCCESS_SCALED_HOST_TEXT_STYLE=mixed ASTRAL_SUCCESS_SCALED_HOST_ROUNDS=20 \
ASTRAL_SUCCESS_SCALED_RECEIVER=process ASTRAL_SUCCESS_SCALED_SEED="$SEED" \
ASTRAL_SUCCESS_SCALED_HOST_OUTPUT="$OUT/scaled" ASTRAL_PERFORMANCE_OUTPUT="$OUT/resources" \
"$OUT/host.test" -test.run='^TestHostSuccessScaledContext$' -test.timeout=200s
```
