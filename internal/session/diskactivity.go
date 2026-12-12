package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"
)

const diskItemType = "item"

// Read both the timestamp and any image references through one checked
// descriptor. ReadAt leaves the offset at zero for the image scan. Limit
// both reads to the size seen at enumeration while the runner can append.
func (d *diskScan) transcript(ctx context.Context, row *SessionDisk, e diskFile) error {
	f, err := openDiskChild(e.dir, e.Name(), false)
	if err != nil {
		return d.openError(err)
	}
	defer f.Close()
	row.recorded, err = d.lastRecordedAt(ctx, f, e.Size())
	if err != nil || len(d.images) == 0 {
		return err
	}

	return d.transcriptImages(ctx, row, io.LimitReader(f, e.Size()))
}

// As in sessionfile.Last, walk backwards past any unterminated write and
// operation records. Keep only the start of a line crossing a block boundary.
// Even a huge tool result or torn tail costs at most two blocks of storage.
func (d *diskScan) lastRecordedAt(ctx context.Context, f *os.File, size int64) (time.Time, error) {
	const block = 64 << 10
	if d.tail == nil {
		d.tail = make([]byte, 2*block)
	}
	var committed, clipped bool
	var carried int
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return time.Time{}, err
		}
		n := min(size, block)
		size -= n
		part := d.tail[block-n : block]
		used, err := f.ReadAt(part, size)
		if errors.Is(err, io.EOF) {
			// A resume can truncate a partial line. Drop the stale suffix.
			committed, clipped, carried = false, false, 0
		} else if err != nil {
			return time.Time{}, err
		}
		data := part[:used+carried]
		for {
			i := bytes.LastIndexByte(data, '\n')
			if i < 0 && size > 0 {
				carried = copy(d.tail[block:], data)
				clipped = clipped || carried < len(data)

				break
			}
			if committed {
				if stamp, ok := diskItemTime(data[i+1:], clipped); ok {
					return stamp, nil
				}
			}
			if i < 0 {
				break
			}
			committed, clipped = true, false
			data = data[:i]
		}
	}

	return time.Time{}, nil
}

func diskItemTime(line []byte, clipped bool) (time.Time, bool) {
	if !bytes.Contains(line, []byte(`"RecordedAt"`)) {
		return time.Time{}, false
	}
	if clipped {
		return diskItemPrefix(line)
	}
	var record struct {
		Type string
		Data struct {
			Item struct{ RecordedAt time.Time }
		}
	}
	if json.Unmarshal(line, &record) != nil || record.Type != diskItemType {
		return time.Time{}, false
	}

	return record.Data.Item.RecordedAt, true
}

// The runner writes type, data.Item and its RecordedAt before the payload.
// Decode that path explicitly on clipped lines so a timestamp quoted in
// an operation update or payload cannot stand in for the item's time.
func diskItemPrefix(line []byte) (time.Time, bool) {
	dec := json.NewDecoder(bytes.NewReader(line))
	for _, want := range []any{json.Delim('{'), "type", diskItemType, "data", json.Delim('{'), "Item", json.Delim('{')} {
		tok, err := dec.Token()
		if err != nil || tok != want {
			return time.Time{}, false
		}
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return time.Time{}, false
		}
		if key == "RecordedAt" {
			var stamp time.Time
			err := dec.Decode(&stamp)

			return stamp, err == nil
		}
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return time.Time{}, false
		}
	}

	return time.Time{}, false
}
