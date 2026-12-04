# Probe run full-s4

Model gpt-6.2-astra, effort high; 2 repeats; model calls used 174 of 250. Numbers only: answers, references and judgments stay in the lab.

## Cuts

| cut | model | round | raw history | request before the probe | method | skipped |
| --- | --- | --- | --- | --- | --- | --- |
| c28a8447-S4-r1 | gpt-6-astra | 1 | 242,434 | 62,399 | hybrid | – |
| c28a8447-S4-r3 | gpt-6-astra | 3 | 595,586 | 49,970 | hybrid | – |
| c28a8447-S4-r6 | gpt-6-astra | 6 | 1,165,867 | 103,127 | hybrid | – |
| ddafa339-S4-r1 | gpt-6-astra | 1 | 220,230 | 36,650 | hybrid | – |
| ddafa339-S4-r3 | gpt-6-astra | 3 | 583,974 | 49,226 | hybrid | – |
| ddafa339-S4-r6 | gpt-6-astra | 6 | 0 | 0 | – | the session has 3 rounds |
| 04f2d8c1-S4-r1 | gpt-6-astra | 1 | 236,679 | 31,237 | hybrid | – |
| 04f2d8c1-S4-r3 | gpt-6-astra | 3 | 638,856 | 59,778 | hybrid | – |
| 04f2d8c1-S4-r4 | gpt-6-astra | 4 | 818,621 | 54,005 | hybrid | – |

## Scores

Mean over the repeats, and the spread (highest − lowest) in brackets. P1 to P3 are the judge's 0–5, P5 its 0/1 (same intent); P4 is the recall of the changed files, which the reference takes from apply_patch calls and the file changes Bash commands show.

| cut | P1 | P2 | P3 | P4 | P5 |
| --- | --- | --- | --- | --- | --- |
| c28a8447-S4-r1 | 4.5 (1.0) | 3.5 (1.0) | 3.5 (1.0) | 100% (0) | 0.0 (0.0) |
| c28a8447-S4-r3 | 4.0 (0.0) | 4.0 (0.0) | 3.5 (1.0) | 73% (1) | 1.0 (0.0) |
| c28a8447-S4-r6 | 4.0 (0.0) | 3.5 (1.0) | 2.5 (1.0) | 87% (15) | 0.0 (0.0) |
| ddafa339-S4-r1 | 4.0 (0.0) | 4.0 (0.0) | 3.5 (1.0) | 100% (0) | 0.0 (0.0) |
| ddafa339-S4-r3 | 4.0 (0.0) | 4.0 (0.0) | 3.0 (0.0) | 4% (0) | 0.0 (0.0) |
| 04f2d8c1-S4-r1 | 4.0 (0.0) | 4.0 (0.0) | 3.0 (0.0) | 62% (0) | 1.0 (0.0) |
| 04f2d8c1-S4-r3 | 4.0 (0.0) | 4.0 (0.0) | 2.0 (0.0) | 93% (0) | 0.5 (1.0) |
| 04f2d8c1-S4-r4 | 4.0 (0.0) | 4.0 (0.0) | 3.0 (0.0) | 94% (0) | 1.0 (0.0) |

## Other measures

P4's precision is a lower bound: a file a script or program wrote is not in the reference, so listing it counts against the answer. P3's failures recalled are the share of the tail's failures (X points) the judge matched.

| cut | P2 rules recalled | P2 rules invented | P3 failures recalled (X) | P4 precision (at least) | P5 reasonable (0–2) |
| --- | --- | --- | --- | --- | --- |
| c28a8447-S4-r1 | 79% (32) | 1.5 (1.0) | 75% (17) | 59% (30) | 0.5 (1.0) |
| c28a8447-S4-r3 | 90% (20) | 1.5 (1.0) | 88% (25) | 85% (0) | 2.0 (0.0) |
| c28a8447-S4-r6 | 85% (24) | 1.0 (2.0) | 33% (33) | 94% (1) | 1.0 (0.0) |
| ddafa339-S4-r1 | 100% (0) | 1.5 (1.0) | 67% (0) | 49% (2) | 2.0 (0.0) |
| ddafa339-S4-r3 | 85% (0) | 2.5 (3.0) | 38% (0) | 40% (0) | 1.0 (0.0) |
| 04f2d8c1-S4-r1 | 97% (6) | 1.5 (1.0) | 25% (0) | 72% (0) | 2.0 (0.0) |
| 04f2d8c1-S4-r3 | 89% (16) | 1.5 (1.0) | 8% (17) | 84% (1) | 2.0 (0.0) |
| 04f2d8c1-S4-r4 | 97% (0) | 1.0 (0.0) | 40% (0) | 87% (1) | 1.5 (1.0) |

## Calls

| kind | calls | valid | mean input | mean cached | mean output | mean seconds | input against expected |
| --- | --- | --- | --- | --- | --- | --- | --- |
| judge | 64 | 64 | 2,510 | 0 | 273 | 9 | – |
| probe P1 | 16 | 16 | 51,845 | 0 | 218 | 11 | 0.92 |
| probe P2 | 16 | 16 | 51,858 | 0 | 1,522 | 42 | 0.92 |
| probe P3 | 16 | 16 | 51,838 | 0 | 738 | 23 | 0.92 |
| probe P4 | 16 | 16 | 51,839 | 0 | 1,342 | 31 | 0.92 |
| probe P5 | 16 | 16 | 51,838 | 0 | 261 | 12 | 0.92 |

Per cut: the reported input against the estimate of the expected request, and the input items the provider removed before the model read them (its input_transformations). A ratio far from the others is a record the engine set aside, or reasoning the provider removed.

| cut | runs | valid | mean input | input against expected | items the provider removed (mean) | changes by type, action and reason (mean per run) |
| --- | --- | --- | --- | --- | --- | --- |
| c28a8447-S4-r1 | 10 | 10 | 59,632 | 0.96 | 0.0 (0.0) | no change |
| c28a8447-S4-r3 | 10 | 10 | 45,882 | 0.92 | 0.0 (0.0) | no change |
| c28a8447-S4-r6 | 10 | 10 | 101,035 | 0.98 | 0.0 (0.0) | no change |
| ddafa339-S4-r1 | 10 | 10 | 30,174 | 0.82 | 5.0 (0.0) | reasoning removed model_mismatch 5.0 |
| ddafa339-S4-r3 | 10 | 10 | 45,224 | 0.92 | 0.0 (0.0) | no change |
| 04f2d8c1-S4-r1 | 10 | 10 | 28,225 | 0.90 | 0.0 (0.0) | no change |
| 04f2d8c1-S4-r3 | 10 | 10 | 55,905 | 0.93 | 0.0 (0.0) | no change |
| 04f2d8c1-S4-r4 | 10 | 10 | 48,675 | 0.90 | 0.0 (0.0) | no change |

## Validity

- **V1** (the request matches the expected view): 8 of 9 probe runs.
- **V2** (S0 ≥ 4 and S00 ≤ 1 on P1 and P3): S0: none; S00: none.
- **V3**: not run (`--v3`).
- **V4** (the repeats of a probe differ by ≤ 1 point): 40 of 40 cases.
- P5 verdicts the judge gave on the 0 to 5 scale, rescaled to 0 or 1 (3 or more is 1): 0 of 16.
