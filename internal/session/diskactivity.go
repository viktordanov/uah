package session

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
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
	row.diskActivity, err = d.lastRecordedAt(ctx, f, e.Size())
	if err != nil || len(d.images) == 0 {
		return err
	}

	return d.transcriptImages(ctx, row, io.LimitReader(f, e.Size()))
}

// Only a committed item may take precedence over sidecar activity.
// A header without an item supplies a creation date as a last resort.
type diskActivity struct {
	recorded time.Time
	header   time.Time
}

// As in sessionfile.Last, walk backwards past any unterminated write
// and operation records. end includes the committing newline. The first
// block finds line boundaries, the second streams a line that spans blocks.
func (d *diskScan) lastRecordedAt(ctx context.Context, f *os.File, size int64) (diskActivity, error) {
	const block = 64 << 10
	if d.tail == nil {
		d.tail = make([]byte, 2*block)
	}
	var end int64
	for size > 0 {
		if err := ctx.Err(); err != nil {
			return diskActivity{}, err
		}
		n := min(size, block)
		size -= n
		used, err := f.ReadAt(d.tail[:n], size)
		if errors.Is(err, io.EOF) {
			// A resume can truncate a partial line. Drop the stale suffix.
			end = 0
		} else if err != nil {
			return diskActivity{}, err
		}
		data := d.tail[:used]
		for {
			i := bytes.LastIndexByte(data, '\n')
			if i < 0 && size > 0 {
				break
			}
			start := size + int64(i+1)
			if end > start {
				stamp, err := diskLineTime(ctx, f, start, end, data[i+1:], d.tail[block:])
				if err != nil || stamp != (diskActivity{}) {
					return stamp, err
				}
			}
			if i < 0 {
				break
			}
			end = start
			data = data[:i]
		}
	}

	return diskActivity{}, nil
}

type diskActivityRecord struct {
	Type diskText
	Data struct {
		Item    struct{ RecordedAt diskText }
		Session struct{ CreatedAt diskText }
	}
}

// Only a string belongs in these fields. Read one token so an unexpected
// object or array in place of a string cannot cause a whole-value read.
type diskText string

func (s *diskText) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if tok.Kind() != '"' {
		return errDiskLine
	}
	*s = diskText(tok.String())

	return nil
}

func diskLineTime(ctx context.Context, f *os.File, start, end int64, line, buf []byte) (diskActivity, error) {
	var record diskActivityRecord
	if end-start == int64(len(line))+1 {
		if json.Unmarshal(line, &record) != nil {
			return diskActivity{}, nil
		}
	} else {
		src := io.NewSectionReader(f, start, end-start)
		var err error
		record, err = readDiskActivity(ctx, src, buf)
		if err != nil {
			return diskActivity{}, err
		}
	}
	var stamp diskActivity
	switch {
	case record.Type == diskItemType:
		stamp.recorded, _ = time.Parse(time.RFC3339Nano, string(record.Data.Item.RecordedAt))
	case start == 0 && record.Type == "session":
		stamp.header, _ = time.Parse(time.RFC3339Nano, string(record.Data.Session.CreatedAt))
	}

	return stamp, nil
}

func readDiskActivity(ctx context.Context, src *io.SectionReader, buf []byte) (diskActivityRecord, error) {
	r := diskLineReader{ctx: ctx, src: src, remaining: src.Size(), buf: buf}
	var record diskActivityRecord
	// Keep sessionfile's field matching and duplicate-name behavior. The
	// v1 error mode would first buffer and validate the entire line.
	err := jsonv2.UnmarshalRead(&r, &record, json.DefaultOptionsV1(), json.ReportErrorsWithLegacySemantics(false))
	if err != nil {
		// Malformed or truncated metadata is unusable, but a real read
		// error or a cancellation must stop the scan.
		return diskActivityRecord{}, r.failure
	}

	return record, nil
}
