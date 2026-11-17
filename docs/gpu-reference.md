# GPU selection reference

The GPU picker shows nominal VRAM and historical reference consumption in CU/h,
rounded to one decimal place. These are estimates for comparing choices, not live
quotes for the signed-in account. Rates can change with account, machine shape and
time. The dashboard's running account ledger remains the authority for billing.
Usable VRAM can be lower than nominal capacity (for example, ECC reserves memory).

| Choice | Nominal VRAM | Reference CU/h |
|---|---|---|
| G4 (RTX PRO 6000) | 96 GB | about 10.1 |
| H100 | 80 GB | about 18.0 |
| A100 | 40/80 GB | about 5.3–8.9 |
| L4 | 24 GB | about 1.5–1.7 |
| T4 | 16 GB | about 1.1–1.3 |

Sources reviewed on 2026-11-17:

- [Service project's G4 observations](https://github.com/incredible404-rgb/colab-gpu-llm-service/blob/v1.0.1/references/cu-budget.md): 10.05 CU/h on 2026-11-07.
- [AgenticColab's measured shapes](https://github.com/jouyang4/AgenticColab#shapes): T4 standard/high RAM 1.07/1.27, L4 1.54, A100 40/80 GB 5.30/6.77 CU/h.
- [Chris McCormick's March 2026 measurements](https://mccormickml.com/2024/04/23/colab-gpus-features-and-pricing/): L4 1.71 CU/h and nominal/usable VRAM details.
- [A100 user's rate increase report](https://github.com/googlecolab/colabtools/issues/6194): 80 GB A100 rose to 8.88 CU/h during a run in October 2026.
- [H100 user's observation](https://www.reddit.com/r/GoogleColab/comments/1r6pt7n/colab_g4_new_card_nvidia_rtx_pro_6000_blackwell/): 18.02 CU/h. This is a historical user report, not an official price.

The bridge requests high RAM for A100 and T4, and retries with the default shape
if unavailable. A100's memory and reference rate therefore cover both shapes.
The read-only `ccu-info` response exposes the current account-wide consumption
and eligible GPU names, without per-choice prices or VRAM; populating a price
table must never allocate GPUs just to measure their rates.

Update the reference values in `console/connection.go` and this document together.
