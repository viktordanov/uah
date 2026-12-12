package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/sessionfile"
)

// The image store names each blob by its contents. A fork or a second
// paste can refer to the same file. Charge the store only once.
type diskImage struct {
	size   int64
	owner  *SessionDisk
	shared bool
}

func (d *diskScan) image(ctx context.Context, e diskFile) error {
	if e.IsDir() {
		return d.other(ctx, e)
	}
	d.images[e.Name()] = &diskImage{size: e.Size()}

	return nil
}

func (d *diskScan) reference(row *SessionDisk, text string) {
	if len(d.images) == 0 {
		return
	}
	_, refs := images.Split(text)
	for _, ref := range refs {
		if img := d.images[ref.Ref]; img != nil {
			if img.owner != nil && img.owner != row {
				img.shared = true
			}
			img.owner = row
		}
	}
}

// transcriptImages visits complete lines only, decoding only candidates
// containing an image tag. Tool output and quoted tags in a model response
// are not image attachments. No blob or transcript is kept in memory.
func (d *diskScan) transcriptImages(ctx context.Context, row *SessionDisk, src io.Reader) error {
	r := bufio.NewReaderSize(src, 64<<10)
	var line []byte
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		part, err := r.ReadSlice('\n')
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case errors.Is(err, bufio.ErrBufferFull):
			// A tool result can span many buffers. Do not retain an
			// unbounded line, even from a damaged file.
			if len(line) <= diskRecordLimit {
				line = append(line, part...)
			}
		case err != nil:
			return err
		case len(line) == 0:
			d.inputImages(row, part)
		default:
			if len(line)+len(part) <= diskRecordLimit {
				line = append(line, part...)
				d.inputImages(row, line)
			}
			line = line[:0]
		}
	}
}

func (d *diskScan) inputImages(row *SessionDisk, line []byte) {
	// An importer may use a Unicode escape for any ASCII byte of the tag.
	if !bytes.Contains(line, []byte("uah-image ")) && !bytes.Contains(line, []byte(`\u00`)) {
		return
	}
	var record struct {
		Type string                          `json:"type"`
		Data struct{ Item sessionfile.Item } `json:"data"`
	}
	if json.Unmarshal(line, &record) != nil || record.Type != diskItemType || record.Data.Item.Kind != sessionfile.KindInput {
		return
	}
	var input sessionfile.Input
	if record.Data.Item.Decode(&input) != nil || input.Kind != sessionfile.InputExternal {
		return
	}
	if text, err := input.Text(); err == nil {
		d.reference(row, text)
	}
}
