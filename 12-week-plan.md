# 12 周 LLM 与 AI Agent 自学计划（Colab Pro 版）

本计划按**每周投入 10–15 小时**设计，覆盖现代 LLM 底层原理（CS336）、Agent 工程与评测（CS329Z）以及高阶 Agent 训练/系统收官（CMU 11-768），针对 **Colab Pro 单卡算力**进行了作业裁剪与预算控制。

## Colab Pro 算力分配策略

- **预算控制**：全程预估总消耗约 **180 Compute Units (CU)**，用前期结余兜底后期强化学习实验。
- **分工纪律**：CPU 过单元测试 → L4 跑调试与小实验 → A100 跑最终训练与 RL 采样。

| 运行时类型 | 显存 / 内存 | 参考消耗速率（动态） | 定位 |
| :--- | :--- | :--- | :--- |
| **CPU / 高内存 CPU** | 12–51 GB RAM | ~0.07–0.24 CU/h | 写代码、跑 `pytest` 单测、CS336 数据清洗（MinHash） |
| **L4 GPU（主力卡）** | 22.5 GB VRAM | ~1.7–2.0 CU/h | 原生支持 `bf16` 与 Triton，承担 80% 调试、中小规模训练与 vLLM 推理 |
| **A100 GPU（攻坚卡）** | 40 GB / 80 GB | ~5.3–9.0 CU/h | 最终完整训练跑分、FlashAttention 基准测试、GRPO/RL 采样 |
| **T4 GPU** | 15 GB VRAM | ~1.1–1.2 CU/h | 不支持原生 `bf16` 与现代 Triton 算子优化，尽量避开 |

---

## 阶段一（第 1–2 周）：现代 LLM 速通与 Colab 工程基建

| 周次 | 核心课程与资料 | 动手实验与交付物 | Colab 配置与预算 |
| :--- | :--- | :--- | :--- |
| **第 1 周** | Andrej Karpathy *Zero to Hero*（Tokenizer + GPT-2）；精听 CS224N Transformer & Pretraining | 复现简化版 GPT-2 并完成前向/反向传播验证；手推 Attention 矩阵维度与显存占用 | CPU + 少量 L4（~5 CU） |
| **第 2 周** | CS336 Lecture 1–4（Tokenization、`einops`、FLOPs/显存账本、现代架构） | 搭建 Colab + Google Drive + Git + `uv` 模板仓库；手算 100M 参数模型的训练显存与算力表 | 纯 CPU（~0–2 CU） |

---

## 阶段二（第 3–6 周）：CS336 底层与后训练攻坚（单卡裁剪版）

| 周次 | 核心课程与作业 | 动手实验与单卡裁剪策略 | Colab 配置与预算 |
| :--- | :--- | :--- | :--- |
| **第 3 周** | **CS336 Assignment 1（上）**：Basics | 从零实现 BPE Tokenizer、RMSNorm、RoPE、SwiGLU 和 Transformer LM，通过全部基础单测 | 纯 CPU（~2 CU） |
| **第 4 周** | **CS336 Assignment 1（下）**：训练循环与消融 | 手写 AdamW、Cosine LR、梯度裁剪；在 TinyStories 上训练最小语言模型并对比消融 Loss 曲线 | L4 调参 + A100 跑终版（~30 CU） |
| **第 5 周** | **CS336 Assignment 2（精选）+ A3/A4** | **必做**：`torch.profiler` 剖析瓶颈、手写 Triton FlashAttention-2、A3 Scaling Laws 拟合、A4 数据去重过滤。<br>**裁剪**：跳过多卡 DDP 硬件实测，用 CPU `gloo` 模拟双进程验证逻辑 | 高内存 CPU + L4/A100（~25 CU） |
| **第 6 周** | **CS336 Assignment 5**：Alignment & Reasoning RL | 用 0.5B–1.5B 小尺寸开源模型（`bf16`/LoRA）跑通 SFT + 数学推理 GRPO；时间充裕补做选修 DPO | L4 调试 + A100 跑 Rollout（~35 CU） |

---

## 阶段三（第 7–10 周）：CS329Z Agent 工程、数据与评测

| 周次 | 核心课程与资料 | 动手实验与交付物 | Colab 配置与预算 |
| :--- | :--- | :--- | :--- |
| **第 7 周** | **CS329Z System（上）**：Workflow vs. Agent、工具调用/MCP、ReAct/CodeAct/Reflexion | 不依赖重型框架，手写含工具校验与沙箱执行的 ReAct/CodeAct 核心循环，对比 CoT 与 ReAct 失败模式 | CPU / 外部 API（~2 CU） |
| **第 8 周** | **CS329Z System（下）**：上下文压缩、Memory、多 Agent；辅修 **MIT 6.5940** 推理量化 | 为 Agent 增加分层记忆与上下文截断；在 Colab 上用 vLLM / 量化实测单卡并发吞吐与 KV Cache 上限 | L4（~15 CU） |
| **第 9 周** | **CS329Z Data & Evals**：轨迹数据飞轮、合成数据筛选、LLM-as-a-Judge | 构建 30–50 条边界用例的微型评测集，实现“确定性规则断言 + LLM 裁判”双层打分并持久化 Trace | CPU / 外部 API（~3 CU） |
| **第 10 周** | **CS329Z Coding Agents 专题**（SWE-agent / Claude Code / OpenHands 拆解） | 整合前 3 周模块完成垂直场景 Agent，跑出首版评测基准分与延迟/Token 成本账单 | CPU + 少量 L4（~10 CU） |

---

## 阶段四（第 11–12 周）：CMU 11-768 进阶与双轨收官

精听 CMU 11-768 核心讲座（Tool Use、Long Context、Memory & Skills、Coding Agents 及 Agent 训练），二选一完成收官项目：

| 周次 | 路线 A：偏训练 / 造模型（Agent RL） | 路线 B：偏应用 / 系统工程（落地提效） | Colab 配置与预算 |
| :--- | :--- | :--- | :--- |
| **第 11 周** | 从第 10 周 Trace 中筛选正负轨迹，结合 **HF Smol Course** 与 CS336 A5 管线，对 1.5B–3B 模型做工具调用 SFT + GRPO/DPO | 参考 11-768 重构长上下文与规划脚手架，用 **L4** 部署量化开源小模型做分级路由（小模型干粗活、大模型兜底） | 路线 A：A100（~40 CU）<br>路线 B：L4（~20 CU） |
| **第 12 周** | 在第 9 周评测集上对比“微调前小模型 vs. 微调后小模型 vs. 闭源大模型”指标与成本，整理技术报告与复现代码 | 跑通端到端回归评测，产出含失败归因、指标对比与架构图的开源项目文档 | L4 复测验证（~10 CU） |

---

## Colab Pro 四条保命工程习惯

1. **脚本末尾强制自动断连**：每个训练 Notebook 最后一个 Cell 务必添加：
   ```python
   from google.colab import runtime
   runtime.unassign()
   ```
2. **应对无后台执行限制**：每 15–30 分钟向 Google Drive 存一次 Checkpoint，单次训练控制在 2–4 小时内，配合 `wandb` 远程盯曲线。
3. **严守“CPU 过测再切卡”纪律**：所有 Tensor 维度检查、Tokenizer 测试与单步 Dummy Forward 先在 CPU 跑通再切 GPU。
4. **随时监控真实费率**：开卡前核对右上角资源面板费率，A100 费率飙升或难抢时优先用 L4 + Gradient Accumulation 替代。
