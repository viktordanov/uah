package markdown

import "slices"

// Keep at most 2 MiB of the transcript's layout budget here. Highlighted
// code survives a width change, so give it room independent of documents.
// The count limits also bound how many small entries a lookup can visit.
const (
	maxDocumentBytes  = 1536 << 10
	maxLanguageBytes  = 256
	lexerBytes        = maxLanguageBytes + 64
	maxHighlightBytes = (512 << 10) - maxLexers*lexerBytes
)

// CachedBytes estimates the layout storage retained between draws.
// The transcript and its agent view share one Renderer and charge this
// once, even when both hold references to the same Markdown output.
func (r *Renderer) CachedBytes() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	size := r.code.bytes + len(r.code.lexers)*lexerBytes
	for _, d := range r.docs {
		size += d.cost
	}

	return size
}

func rowsCost(lines []string) int {
	size := 16 * cap(lines)
	for _, line := range lines {
		size += len(line)
	}

	return size
}

// find takes a matching document out of the list before rendering it.
// Keep as many of the most recent layouts as fit behind the new one.
func (r *Renderer) keep(d *doc) {
	if d.cost > maxDocumentBytes && d.streaming && (len(d.lines) > 0 || d.preview.used) {
		// Prefer the finished prefix and open-fence rows to a second
		// copy with gutters. The next delta can still reuse that work.
		d.out = nil
		d.cost = d.layoutCost()
	}
	if d.cost > maxDocumentBytes {
		return
	}
	n, used := 0, d.cost
	for _, old := range r.docs {
		if n+1 >= maxDocs || used+old.cost > maxDocumentBytes {
			break
		}
		n++
		used += old.cost
	}
	clear(r.docs[n:])
	r.docs = slices.Insert(r.docs[:n], 0, d)
}

func (d *doc) layoutCost() int {
	size := 256 + len(d.first) + len(d.rest) + d.source.Cap() +
		len(d.preview.lang) + len(d.preview.complete) + rowsCost(d.preview.rows)
	if d.out == nil {
		return size + rowsCost(d.lines)
	}
	// The finished lines are the prefix of out. Charge their slice
	// storage separately, but count the strings only once.
	return size + 16*cap(d.lines) + rowsCost(d.out)
}

func codeCost(key codeKey, lines []string) int {
	return 192 + len(key.lang) + len(key.code) + rowsCost(lines)
}

func (c *codeCache) keep(key codeKey, lines []string) {
	cost := codeCost(key, lines)
	if cost > maxHighlightBytes {
		return
	}
	for len(c.order) >= maxCached || c.bytes+cost > maxHighlightBytes {
		old := c.order[0]
		c.bytes -= codeCost(old, c.lines[old])
		delete(c.lines, old)
		c.order[0] = codeKey{} // the backing array must release the source too
		c.order = c.order[1:]
	}
	c.lines[key] = lines
	c.order = append(c.order, key)
	c.bytes += cost
}
