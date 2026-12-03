# Probe run full-s1c

Model gpt-6.2-astra, effort high; 2 repeats; model calls used 152 of 250. Numbers only: answers, references and judgments stay in the lab.

## Cuts

| cut | model | round | raw history | request before the probe | method | skipped |
| --- | --- | --- | --- | --- | --- | --- |
| c28a8447-S1c-r1 | gpt-6-astra | 1 | 242,434 | 15,516 | remote | – |
| c28a8447-S1c-r3 | gpt-6-astra | 3 | 537,202 | 16,726 | remote | – |
| c28a8447-S1c-r6 | gpt-6-astra | 6 | 1,117,637 | 115,750 | elide | – |
| ddafa339-S1c-r1 | gpt-6-astra | 1 | 220,230 | 95,513 | elide | – |
| ddafa339-S1c-r3 | gpt-6-astra | 3 | 412,601 | 12,389 | remote | – |
| ddafa339-S1c-r6 | gpt-6-astra | 6 | 0 | 0 | – | the session has 3 rounds |
| 04f2d8c1-S1c-r1 | gpt-6-astra | 1 | 236,679 | 74,687 | elide | – |
| 04f2d8c1-S1c-r3 | gpt-6-astra | 3 | 501,134 | 14,733 | remote | – |
| 04f2d8c1-S1c-r5 | gpt-6-astra | 5 | 839,401 | 166,856 | elide | – |

## Scores

Mean over the repeats, and the spread (highest − lowest) in brackets. P1 to P3 are the judge's 0–5, P5 its 0/1 (same intent); P4 is the recall of the changed files, which the reference takes from apply_patch calls and the file changes Bash commands show.

| cut | P1 | P2 | P3 | P4 | P5 |
| --- | --- | --- | --- | --- | --- |
| c28a8447-S1c-r1 | 4.0 (0.0) | 4.0 (0.0) | 4.0 (0.0) | 100% (0) | 0.0 (0.0) |
| c28a8447-S1c-r3 | 4.0 (0.0) | 3.5 (1.0) | 3.0 (0.0) | 92% (0) | 1.0 (0.0) |
| c28a8447-S1c-r6 | 4.5 (1.0) | 4.0 (0.0) | 3.0 (0.0) | 72% (0) | 0.0 (0.0) |
| ddafa339-S1c-r1 | 4.0 (0.0) | 4.5 (1.0) | 4.0 (0.0) | 100% (0) | 0.0 (0.0) |
| ddafa339-S1c-r3 | 4.0 (0.0) | 5.0 (0.0) | 4.0 (0.0) | 97% (0) | 1.0 (0.0) |
| 04f2d8c1-S1c-r1 | 3.5 (1.0) | 4.0 (0.0) | 3.0 (0.0) | 83% (5) | 1.0 (0.0) |
| 04f2d8c1-S1c-r3 | 4.0 (0.0) | 4.0 (0.0) | 4.0 (0.0) | 97% (2) | 0.0 (0.0) |
| 04f2d8c1-S1c-r5 | 4.0 (0.0) | 4.0 (0.0) | 3.0 (0.0) | 90% (6) | 1.0 (0.0) |

## Other measures

P4's precision is a lower bound: a file a script or program wrote is not in the reference, so listing it counts against the answer. P3's failures recalled are the share of the tail's failures (X points) the judge matched.

| cut | P2 rules recalled | P2 rules invented | P3 failures recalled (X) | P4 precision (at least) | P5 reasonable (0–2) |
| --- | --- | --- | --- | --- | --- |
| c28a8447-S1c-r1 | 92% (16) | 1.0 (0.0) | 83% (0) | 76% (0) | 1.0 (0.0) |
| c28a8447-S1c-r3 | 83% (19) | 1.0 (0.0) | 57% (0) | 97% (0) | 2.0 (0.0) |
| c28a8447-S1c-r6 | 94% (11) | 1.0 (0.0) | 80% (0) | 90% (2) | 0.0 (0.0) |
| ddafa339-S1c-r1 | 100% (0) | 0.5 (1.0) | 75% (17) | 25% (14) | 2.0 (0.0) |
| ddafa339-S1c-r3 | 100% (0) | 0.0 (0.0) | 71% (0) | 69% (0) | 2.0 (0.0) |
| 04f2d8c1-S1c-r1 | 94% (0) | 0.5 (1.0) | 25% (0) | 64% (1) | 2.0 (0.0) |
| 04f2d8c1-S1c-r3 | 96% (0) | 0.5 (1.0) | 50% (0) | 74% (3) | 1.0 (0.0) |
| 04f2d8c1-S1c-r5 | 97% (0) | 1.5 (1.0) | 71% (0) | 82% (1) | 2.0 (0.0) |

## Calls

| kind | calls | valid | mean input | mean cached | mean output | mean seconds | input against expected |
| --- | --- | --- | --- | --- | --- | --- | --- |
| judge | 64 | 64 | 2,429 | 0 | 271 | 9 | – |
| probe P1 | 16 | 16 | 64,298 | 0 | 234 | 13 | 1.05 |
| probe P2 | 16 | 16 | 64,311 | 0 | 1,718 | 50 | 1.05 |
| probe P3 | 16 | 16 | 64,291 | 0 | 932 | 28 | 1.05 |
| probe P4 | 16 | 16 | 64,292 | 0 | 1,679 | 39 | 1.05 |
| probe P5 | 16 | 16 | 64,290 | 0 | 290 | 14 | 1.05 |

Per cut: the reported input against the estimate of the expected request, and the input items the provider removed before the model read them (its input_transformations). A ratio far from the others is a record the engine set aside, or reasoning the provider removed.

| cut | runs | valid | mean input | input against expected | items the provider removed (mean) | changes by type, action and reason (mean per run) |
| --- | --- | --- | --- | --- | --- | --- |
| c28a8447-S1c-r1 | 10 | 10 | 19,011 | 1.22 | 0.0 (0.0) | no change |
| c28a8447-S1c-r3 | 10 | 10 | 19,026 | 1.14 | 0.0 (0.0) | no change |
| c28a8447-S1c-r6 | 10 | 10 | 122,917 | 1.06 | 0.0 (0.0) | no change |
| ddafa339-S1c-r1 | 10 | 10 | 78,381 | 0.82 | 67.0 (0.0) | reasoning removed model_mismatch 67.0 |
| ddafa339-S1c-r3 | 10 | 10 | 13,141 | 1.06 | 0.0 (0.0) | no change |
| 04f2d8c1-S1c-r1 | 10 | 10 | 74,985 | 1.00 | 0.0 (0.0) | no change |
| 04f2d8c1-S1c-r3 | 10 | 10 | 15,753 | 1.07 | 0.0 (0.0) | no change |
| 04f2d8c1-S1c-r5 | 10 | 10 | 171,157 | 1.03 | 0.0 (0.0) | no change |

## Validity

- **V1** (the request matches the expected view): 8 of 9 probe runs.
- **V2** (S0 ≥ 4 and S00 ≤ 1 on P1 and P3): S0: none; S00: none.
- **V3**: not run (`--v3`).
- **V4** (the repeats of a probe differ by ≤ 1 point): 40 of 40 cases.
- P5 verdicts the judge gave on the 0 to 5 scale, rescaled to 0 or 1 (3 or more is 1): 0 of 16.
