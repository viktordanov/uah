package session

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"time"

	"github.com/viktordanov/uah/internal/sessionfile"
)

var errUsageRecord = errors.New("unrecognized or incomplete usage log")

// usageCut is the byte range of the items member and one adjacent
// comma, never a re-encoding of the containing object. Unknown provider
// fields, tool estimates and even the spelling of numbers survive.
type usageCut struct {
	start, end    int
	trailingComma bool
}

// UnmarshalJSONFrom runs only at Response.Usage.Raw.attribution.
// The decoder tracks offsets in the original line and rejects duplicate
// keys, including escaped spellings. Only an object is a per-item map.
func (c *usageCut) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	// Struct decoding rejects conflicting case aliases. Restrict changes
	// to the exact two paths written by the supported log formats.
	const path = "/Data/Response/Usage/Raw/attribution"
	if key := d.StackPointer(); d.PeekKind() != '{' || key != path && key != "/data/Item"+path {
		return d.SkipValue()
	}
	if _, err := d.ReadToken(); err != nil {
		return err
	}
	for first := true; d.PeekKind() != '}'; first = false {
		start := d.InputOffset() // just after the opening brace or the preceding value
		key, err := d.ReadToken()
		if err != nil {
			return err
		}
		items := key.String() == "items" && d.PeekKind() == '{'
		if err := d.SkipValue(); err != nil {
			return err
		}
		if items {
			c.start, c.end = int(start), int(d.InputOffset())
			c.trailingComma = first && d.PeekKind() != '}'
		}
	}
	_, err := d.ReadToken()

	return err
}

// Events are bare runner items. The journal wraps those same items
// and also carries a versioned header and operation updates.
// Match the runner's case-insensitive struct fields so aliases of one
// field are rejected as duplicates. Raw is a map, with exact provider keys.
type usageRecord struct {
	Type     string `json:"type"`
	Sequence uint64
	Kind     sessionfile.Kind
	Data     struct {
		Response struct {
			Usage struct {
				Raw struct {
					Attribution usageCut `json:"attribution"`
				}
			}
		}
	}
}

type usageJournal struct {
	id   string // empty for events
	next uint64
}

func (j *usageJournal) cut(line []byte) (usageCut, error) {
	var item usageRecord
	if j.id == "" {
		if json.Unmarshal(line, &item, json.MatchCaseInsensitiveNames(true)) != nil {
			return usageCut{}, errUsageRecord
		}
		if item.Type == "error" && item.Kind == "" {
			return usageCut{}, nil
		}
		if item.Type != "" || item.Kind == "" || item.Sequence == 0 {
			return usageCut{}, errUsageRecord
		}
	} else {
		var err error
		item, err = j.record(line)
		if err != nil {
			return usageCut{}, err
		}
	}
	if item.Kind != sessionfile.KindModelResponse {
		return usageCut{}, nil
	}
	cut := item.Data.Response.Usage.Raw.Attribution
	if cut.trailingComma {
		// An initial member has no leading comma. The decoder already
		// validated that another member follows.
		i := bytes.IndexByte(line[cut.end:], ',')
		if i < 0 {
			return usageCut{}, errUsageRecord
		}
		cut.end += i + 1
	}

	return cut, nil
}

func (j *usageJournal) record(line []byte) (usageRecord, error) {
	var entry struct {
		Type string `json:"type"`
		Data struct {
			Version int
			Session struct {
				ID        string
				CreatedAt time.Time
			}
			Item      usageRecord
			Operation struct{ ID string }
		} `json:"data"`
	}
	if json.Unmarshal(line, &entry, json.MatchCaseInsensitiveNames(true)) != nil {
		return usageRecord{}, errUsageRecord
	}
	d := entry.Data
	switch {
	case j.next == 0:
		if entry.Type != "session" || d.Version != sessionfile.Version || d.Session.ID != j.id || d.Session.CreatedAt.IsZero() {
			return usageRecord{}, errUsageRecord
		}
		j.next = 1
	case entry.Type == diskItemType:
		if d.Item.Sequence != j.next || d.Item.Kind == "" {
			return usageRecord{}, errUsageRecord
		}
		j.next++
		return d.Item, nil
	case entry.Type != "operation" || d.Operation.ID == "":
		return usageRecord{}, errUsageRecord
	}

	return usageRecord{}, nil
}
