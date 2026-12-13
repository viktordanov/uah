---
id: tmpdir
description: The session's private $TMPDIR and what it is for
when: {sandbox: [read-only, workspace-write]}
---
$TMPDIR ({{tmpdir}}) is this session's private scratch directory, writable in every mode: use it for temporary files. To opt in to a disposable Go build cache, write GOCACHE="$UAH_GO_CACHE" directly in the Bash command.
