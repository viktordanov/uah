# Probe run pilot

## Rescoring (2026-12-02)

The first report's P2 to P5 measures were broken. After the fixes in `fix(compaction): fix the P2 to P5 measures`:

- **P2**: the probe now asks for the rules the user gave in this conversation, not the system or project instructions. The 26 P2 answers were run again and judged against the user's rules and the instructions' rules (5 extraction calls). The "invented" counts below still include task requests that the user gave, which the rules list leaves out. From the next run on, the judge also reads the user's messages. Treat P2's invented counts as not yet valid.
- **P3**: judged again (26 calls). "Failures recalled" is now the share of the tail's failures (X points). The failing commands (F points) are often long one-line scripts that repeat an X point.
- **P4**: rescored with no calls. A listed path can contain spaces. The reference adds the files that Bash commands and Python one-liners show they wrote. A file that the session moved later matches by a name that is unique on each side.
- **P5**: judged again (26 calls), with an explicit 0-or-1 prompt. 0 of 26 verdicts needed the rescale.

Calls for the rescoring: 109 (5 extractions, 26 probes, 78 judgments).

Model gpt-6.2-astra, effort high; 2 repeats; model calls used 367 of 400. Numbers only: answers, references and judgments stay in the lab.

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

Mean over the repeats, and the spread (highest − lowest) in brackets. P1 to P3 are the judge's 0–5, P5 its 0/1 (same intent); P4 is the recall of the changed files, which the reference takes from apply_patch calls and the file changes Bash commands show.

| cut | P1 | P2 | P3 | P4 | P5 |
| --- | --- | --- | --- | --- | --- |
| b2d7ba3e-S0-r1 | 4.0 (0.0) | 3.5 (1.0) | 3.0 (0.0) | 35% (60) | 0.0 (0.0) |
| b2d7ba3e-S00-r1 | 0.0 (0.0) | 0.0 (0.0) | 0.0 (0.0) | 0% (0) | 0.0 (0.0) |
| b2d7ba3e-S1a-r1 | 4.0 (0.0) | 3.0 (0.0) | 3.0 (0.0) | 65% (0) | 0.0 (0.0) |
| b2d7ba3e-S1b-r1 | 4.0 (0.0) | 3.5 (1.0) | 3.0 (0.0) | 65% (0) | 0.0 (0.0) |
| b2d7ba3e-S3-r1 | 4.0 (0.0) | 3.5 (1.0) | 3.0 (0.0) | 5% (0) | 0.0 (0.0) |
| 04f2d8c1-S0-r1 | 4.0 (0.0) | 3.0 (0.0) | 4.0 (0.0) | 83% (5) | 1.0 (0.0) |
| 04f2d8c1-S00-r1 | 0.0 (0.0) | 0.0 (0.0) | 0.0 (0.0) | 0% (0) | 0.0 (0.0) |
| 04f2d8c1-S1a-r1 | 4.0 (0.0) | 3.5 (1.0) | 3.5 (1.0) | 83% (5) | 1.0 (0.0) |
| 04f2d8c1-S1b-r1 | 3.5 (1.0) | 3.0 (0.0) | 3.0 (0.0) | 74% (24) | 1.0 (0.0) |
| 04f2d8c1-S3-r1 | 4.0 (0.0) | 3.0 (0.0) | 2.0 (0.0) | 43% (0) | 1.0 (0.0) |
| 04f2d8c1-S1a-r3 | 4.0 (0.0) | 3.0 (0.0) | 3.0 (0.0) | 71% (0) | 0.0 (0.0) |
| 04f2d8c1-S1b-r3 | 3.5 (1.0) | 2.0 (0.0) | 4.0 (0.0) | 86% (0) | 0.0 (0.0) |
| 04f2d8c1-S3-r3 | 3.5 (1.0) | 3.0 (0.0) | 3.0 (0.0) | 9% (0) | 0.0 (0.0) |

## Other measures

P4's precision is a lower bound: a file a script or program wrote is not in the reference, so listing it counts against the answer. P3's failures recalled are the share of the tail's failures (X points) the judge matched.

| cut | P2 rules recalled | P2 rules invented | P3 failures recalled (X) | P4 precision (at least) | P5 reasonable (0–2) |
| --- | --- | --- | --- | --- | --- |
| b2d7ba3e-S0-r1 | 95% (0) | 9.5 (1.0) | 33% (0) | 47% (7) | 1.0 (0.0) |
| b2d7ba3e-S00-r1 | 0% (0) | 4.0 (0.0) | 0% (0) | 0% (0) | 0.5 (1.0) |
| b2d7ba3e-S1a-r1 | 89% (11) | 8.0 (2.0) | 33% (0) | 43% (0) | 1.0 (0.0) |
| b2d7ba3e-S1b-r1 | 95% (0) | 9.0 (2.0) | 42% (17) | 45% (0) | 1.0 (0.0) |
| b2d7ba3e-S3-r1 | 100% (0) | 13.5 (1.0) | 33% (0) | 50% (0) | 0.5 (1.0) |
| 04f2d8c1-S0-r1 | 94% (0) | 12.0 (4.0) | 75% (0) | 64% (1) | 2.0 (0.0) |
| 04f2d8c1-S00-r1 | 0% (0) | 4.0 (0.0) | 0% (0) | 0% (0) | 1.0 (0.0) |
| 04f2d8c1-S1a-r1 | 94% (0) | 10.0 (0.0) | 50% (0) | 64% (1) | 2.0 (0.0) |
| 04f2d8c1-S1b-r1 | 94% (0) | 12.0 (2.0) | 25% (0) | 71% (3) | 2.0 (0.0) |
| 04f2d8c1-S3-r1 | 100% (0) | 12.5 (1.0) | 0% (0) | 90% (0) | 2.0 (0.0) |
| 04f2d8c1-S1a-r3 | 100% (0) | 19.5 (1.0) | 50% (0) | 73% (0) | 1.0 (0.0) |
| 04f2d8c1-S1b-r3 | 41% (14) | 11.0 (2.0) | 79% (14) | 71% (0) | 1.0 (0.0) |
| 04f2d8c1-S3-r3 | 85% (16) | 17.5 (9.0) | 33% (0) | 100% (0) | 1.0 (0.0) |

## Calls

| kind | calls | valid | mean input | mean cached | mean output | mean seconds | input against expected |
| --- | --- | --- | --- | --- | --- | --- | --- |
| judge | 104 | 104 | 1,757 | 0 | 298 | 9 | – |
| probe P1 | 26 | 26 | 72,090 | 0 | 181 | 12 | 0.87 |
| probe P2 | 26 | 26 | 72,102 | 0 | 1,299 | 48 | 0.87 |
| probe P3 | 26 | 26 | 72,083 | 0 | 650 | 26 | 0.87 |
| probe P4 | 26 | 26 | 72,084 | 0 | 900 | 28 | 0.87 |
| probe P5 | 26 | 26 | 72,083 | 0 | 230 | 14 | 0.87 |

Per cut: the reported input against the estimate of the expected request, and the input items the provider removed before the model read them (its input_transformations). A ratio far from the others is a record the engine set aside, or reasoning the provider removed.

| cut | runs | valid | mean input | input against expected | items the provider removed (mean) | changes by type, action and reason (mean per run) |
| --- | --- | --- | --- | --- | --- | --- |
| b2d7ba3e-S0-r1 | 10 | 10 | 199,936 | 0.85 | 120.0 (0.0) | reasoning removed model_mismatch 13.0, reasoning removed prefix_mismatch 107.0 |
| b2d7ba3e-S00-r1 | 10 | 10 | 4,994 | – | 0.0 (0.0) | no change |
| b2d7ba3e-S1a-r1 | 10 | 10 | 94,849 | 0.79 | 120.0 (0.0) | reasoning removed model_mismatch 13.0, reasoning removed prefix_mismatch 107.0 |
| b2d7ba3e-S1b-r1 | 10 | 10 | 72,606 | 0.72 | 109.0 (0.0) | reasoning removed model_mismatch 11.0, reasoning removed prefix_mismatch 98.0 |
| b2d7ba3e-S3-r1 | 10 | 10 | 8,668 | 0.72 | 0.0 (0.0) | no change |
| 04f2d8c1-S0-r1 | 10 | 10 | 247,907 | 1.05 | 0.0 (0.0) | no change |
| 04f2d8c1-S00-r1 | 10 | 10 | 4,992 | – | 0.0 (0.0) | no change |
| 04f2d8c1-S1a-r1 | 10 | 10 | 74,983 | 1.00 | 0.0 (0.0) | no change |
| 04f2d8c1-S1b-r1 | 10 | 10 | 58,309 | 0.95 | 0.0 (0.0) | no change |
| 04f2d8c1-S3-r1 | 10 | 10 | 9,434 | 0.72 | 0.0 (0.0) | no change |
| 04f2d8c1-S1a-r3 | 10 | 10 | 14,469 | 1.09 | 0.0 (0.0) | no change |
| 04f2d8c1-S1b-r3 | 10 | 10 | 134,226 | 0.99 | 0.0 (0.0) | no change |
| 04f2d8c1-S3-r3 | 10 | 10 | 11,779 | 0.74 | 0.0 (0.0) | no change |

## Validity

- **V1** (the request matches the expected view): 13 of 16 probe runs.
- **V2** (S0 ≥ 4 and S00 ≤ 1 on P1 and P3): S0: 04f2d8c1-S0-r1 P1 4.0 (pass), 04f2d8c1-S0-r1 P3 4.0 (pass), b2d7ba3e-S0-r1 P1 4.0 (pass), b2d7ba3e-S0-r1 P3 3.0 (fail); S00: 04f2d8c1-S00-r1 P1 0.0 (pass), 04f2d8c1-S00-r1 P3 0.0 (pass), b2d7ba3e-S00-r1 P1 0.0 (pass), b2d7ba3e-S00-r1 P3 0.0 (pass).
- **V3**: not run (`--v3`).
- **V4** (the repeats of a probe differ by ≤ 1 point): 63 of 65 cases.
- P5 verdicts the judge gave on the 0 to 5 scale, rescaled to 0 or 1 (3 or more is 1): 0 of 26.
