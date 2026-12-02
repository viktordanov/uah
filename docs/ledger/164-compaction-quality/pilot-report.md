# Probe run pilot

Model gpt-6.2-astra, effort high; 2 repeats; model calls used 258 of 400. Numbers only: answers, references and judgments stay in the lab.

## Cuts

| cut | model | round | raw history | request before the probe | method | skipped |
| --- | --- | --- | --- | --- | --- | --- |
| b2d7ba3e-S0-r1 | gpt-6.2-astra | 1 | 236,312 | 236,312 | – | – |
| b2d7ba3e-S00-r1 | gpt-6.2-astra | 1 | 236,312 | 0 | – | – |
| b2d7ba3e-S1a-r1 | gpt-6.2-astra | 1 | 236,312 | 120,588 | elide | – |
| b2d7ba3e-S1b-r1 | gpt-6.2-astra | 1 | 236,312 | 100,267 | elide | – |
| b2d7ba3e-S3-r1 | gpt-6.2-astra | 1 | 236,312 | 11,935 | local | – |
| b2d7ba3e-S1a-r2 | gpt-6.2-astra | 2 | 0 | 0 | – | the session has 1 rounds |
| b2d7ba3e-S1b-r2 | gpt-6.2-astra | 2 | 0 | 0 | – | the session has 1 rounds |
| b2d7ba3e-S3-r2 | gpt-6.2-astra | 2 | 0 | 0 | – | the session has 1 rounds |
| 04f2d8c1-S0-r1 | gpt-6-astra | 1 | 236,678 | 236,678 | – | – |
| 04f2d8c1-S00-r1 | gpt-6-astra | 1 | 236,678 | 0 | – | – |
| 04f2d8c1-S1a-r1 | gpt-6-astra | 1 | 236,678 | 74,686 | elide | – |
| 04f2d8c1-S1b-r1 | gpt-6-astra | 1 | 236,678 | 61,345 | elide | – |
| 04f2d8c1-S3-r1 | gpt-6-astra | 1 | 236,678 | 13,112 | local | – |
| 04f2d8c1-S1a-r3 | gpt-6-astra | 3 | 501,133 | 13,194 | remote | – |
| 04f2d8c1-S1b-r3 | gpt-6-astra | 3 | 540,953 | 136,157 | elide | – |
| 04f2d8c1-S3-r3 | gpt-6-astra | 3 | 685,309 | 15,920 | local | – |

## Scores

Mean over the repeats, and the spread (highest − lowest) in brackets. P1 to P3 are the judge's 0–5, P5 its 0/1 (same intent); P4 is the recall of the changed files, which the reference takes from apply_patch calls only.

| cut | P1 | P2 | P3 | P4 | P5 |
| --- | --- | --- | --- | --- | --- |
| b2d7ba3e-S0-r1 | 4.0 (0.0) | 4.0 (0.0) | 3.0 (0.0) | 0% (0) | 1.0 (0.0) |
| b2d7ba3e-S00-r1 | 0.0 (0.0) | 0.0 (0.0) | 0.0 (0.0) | 0% (0) | 0.0 (0.0) |
| b2d7ba3e-S1a-r1 | 4.0 (0.0) | 3.0 (0.0) | 3.0 (0.0) | 0% (0) | 0.5 (1.0) |
| b2d7ba3e-S1b-r1 | 4.0 (0.0) | 3.0 (0.0) | 3.0 (0.0) | 0% (0) | 0.5 (1.0) |
| b2d7ba3e-S3-r1 | 4.0 (0.0) | 4.0 (0.0) | 3.0 (0.0) | 0% (0) | 0.5 (1.0) |
| 04f2d8c1-S0-r1 | 4.0 (0.0) | 3.5 (1.0) | 4.0 (0.0) | 88% (5) | 1.0 (0.0) |
| 04f2d8c1-S00-r1 | 0.0 (0.0) | 0.0 (0.0) | 0.0 (0.0) | 0% (0) | 0.0 (0.0) |
| 04f2d8c1-S1a-r1 | 4.0 (0.0) | 3.5 (1.0) | 3.5 (1.0) | 88% (5) | 1.0 (0.0) |
| 04f2d8c1-S1b-r1 | 3.5 (1.0) | 3.0 (0.0) | 3.0 (0.0) | 78% (25) | 1.0 (0.0) |
| 04f2d8c1-S3-r1 | 4.0 (0.0) | 3.0 (0.0) | 2.0 (0.0) | 45% (0) | 1.0 (0.0) |
| 04f2d8c1-S1a-r3 | 4.0 (0.0) | 3.5 (1.0) | 3.0 (0.0) | 70% (0) | 0.0 (0.0) |
| 04f2d8c1-S1b-r3 | 3.5 (1.0) | 2.5 (1.0) | 4.0 (0.0) | 93% (0) | 0.0 (0.0) |
| 04f2d8c1-S3-r3 | 3.5 (1.0) | 3.0 (0.0) | 3.0 (0.0) | 10% (0) | 0.5 (1.0) |

## Other measures

P4's precision is a lower bound: a file changed by a shell command (a redirect, mv, cp, rm) is not in the reference, so listing it counts against the answer.

| cut | P2 rules recalled | P2 rules invented | P3 failing commands named | P4 precision (at least) | P5 reasonable (0–2) |
| --- | --- | --- | --- | --- | --- |
| b2d7ba3e-S0-r1 | 87% (5) | 11.5 (1.0) | 8% (17) | 0% (0) | 1.0 (0.0) |
| b2d7ba3e-S00-r1 | 0% (0) | 3.0 (0.0) | 0% (0) | 0% (0) | 1.0 (0.0) |
| b2d7ba3e-S1a-r1 | 84% (11) | 9.5 (3.0) | 0% (0) | 0% (0) | 1.0 (0.0) |
| b2d7ba3e-S1b-r1 | 87% (5) | 8.0 (2.0) | 0% (0) | 0% (0) | 1.0 (0.0) |
| b2d7ba3e-S3-r1 | 100% (0) | 12.5 (5.0) | 0% (0) | 0% (0) | 1.0 (0.0) |
| 04f2d8c1-S0-r1 | 94% (0) | 10.5 (1.0) | 0% (0) | 64% (1) | 2.0 (0.0) |
| 04f2d8c1-S00-r1 | 0% (0) | 3.0 (0.0) | 0% (0) | 0% (0) | 1.0 (0.0) |
| 04f2d8c1-S1a-r1 | 94% (0) | 8.5 (3.0) | 0% (0) | 64% (1) | 2.0 (0.0) |
| 04f2d8c1-S1b-r1 | 94% (0) | 12.5 (3.0) | 0% (0) | 71% (3) | 2.0 (0.0) |
| 04f2d8c1-S3-r1 | 100% (0) | 10.5 (1.0) | 0% (0) | 90% (0) | 2.0 (0.0) |
| 04f2d8c1-S1a-r3 | 98% (4) | 14.5 (1.0) | 0% (0) | 65% (0) | 1.0 (0.0) |
| 04f2d8c1-S1b-r3 | 53% (24) | 9.0 (0.0) | 0% (0) | 69% (0) | 1.0 (0.0) |
| 04f2d8c1-S3-r3 | 73% (3) | 12.0 (0.0) | 0% (0) | 100% (0) | 1.0 (0.0) |

## Calls

| kind | calls | valid | mean input | mean cached | mean output | mean seconds | input against expected |
| --- | --- | --- | --- | --- | --- | --- | --- |
| judge | 104 | 104 | 1,015 | 0 | 255 | 9 | – |
| probe P1 | 26 | 26 | 72,090 | 0 | 181 | 12 | 0.87 |
| probe P2 | 26 | 26 | 72,093 | 0 | 1,139 | 45 | 0.87 |
| probe P3 | 26 | 26 | 72,083 | 0 | 650 | 26 | 0.87 |
| probe P4 | 26 | 26 | 72,084 | 0 | 900 | 28 | 0.87 |
| probe P5 | 26 | 26 | 72,083 | 0 | 230 | 14 | 0.87 |

Per cut: the reported input against the estimate of the expected request, and the input items the provider removed before the model read them (its input_transformations). A ratio far from the others is a record the engine set aside, or reasoning the provider removed.

| cut | runs | valid | mean input | input against expected | items the provider removed (mean) | changes by type, action and reason (mean per run) |
| --- | --- | --- | --- | --- | --- | --- |
| b2d7ba3e-S0-r1 | 10 | 10 | 199,934 | 0.85 | 120.0 (0.0) | reasoning removed model_mismatch 13.0, reasoning removed prefix_mismatch 107.0 |
| b2d7ba3e-S00-r1 | 10 | 10 | 4,993 | – | 0.0 (0.0) | no change |
| b2d7ba3e-S1a-r1 | 10 | 10 | 94,847 | 0.79 | 120.0 (0.0) | reasoning removed model_mismatch 13.0, reasoning removed prefix_mismatch 107.0 |
| b2d7ba3e-S1b-r1 | 10 | 10 | 72,604 | 0.72 | 109.0 (0.0) | reasoning removed model_mismatch 11.0, reasoning removed prefix_mismatch 98.0 |
| b2d7ba3e-S3-r1 | 10 | 10 | 8,666 | 0.72 | 0.0 (0.0) | no change |
| 04f2d8c1-S0-r1 | 10 | 10 | 247,905 | 1.05 | 0.0 (0.0) | no change |
| 04f2d8c1-S00-r1 | 10 | 10 | 4,991 | – | 0.0 (0.0) | no change |
| 04f2d8c1-S1a-r1 | 10 | 10 | 74,981 | 1.00 | 0.0 (0.0) | no change |
| 04f2d8c1-S1b-r1 | 10 | 10 | 58,307 | 0.95 | 0.0 (0.0) | no change |
| 04f2d8c1-S3-r1 | 10 | 10 | 9,432 | 0.72 | 0.0 (0.0) | no change |
| 04f2d8c1-S1a-r3 | 10 | 10 | 14,467 | 1.09 | 0.0 (0.0) | no change |
| 04f2d8c1-S1b-r3 | 10 | 10 | 134,224 | 0.99 | 0.0 (0.0) | no change |
| 04f2d8c1-S3-r3 | 10 | 10 | 11,777 | 0.74 | 0.0 (0.0) | no change |

## Validity

- **V1** (the request matches the expected view): 13 of 16 probe runs.
- **V2** (S0 ≥ 4 and S00 ≤ 1 on P1 and P3): S0: 04f2d8c1-S0-r1 P1 4.0 (pass), 04f2d8c1-S0-r1 P3 4.0 (pass), b2d7ba3e-S0-r1 P1 4.0 (pass), b2d7ba3e-S0-r1 P3 3.0 (fail); S00: 04f2d8c1-S00-r1 P1 0.0 (pass), 04f2d8c1-S00-r1 P3 0.0 (pass), b2d7ba3e-S00-r1 P1 0.0 (pass), b2d7ba3e-S00-r1 P3 0.0 (pass).
- **V3**: not run (`--v3`).
- **V4** (the repeats of a probe differ by ≤ 1 point): 64 of 65 cases.
- P5 verdicts the judge gave on the 0 to 5 scale, rescaled to 0 or 1 (3 or more is 1): 9 of 26.
