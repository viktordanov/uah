package app

import (
	"context"
	"fmt"

	"github.com/viktordanov/uah/internal/config"
	"github.com/viktordanov/uah/internal/config/tomledit"
)

// SaveSetting writes one key to the user file (in.ConfigPath) with the
// comment-preserving editor, as the TUI's /config does; a nil value removes
// it. A change that would stop a session from starting with these inputs,
// such as fast mode with a provider that has no priority processing, is
// undone and returned as the error. It holds the file's lock throughout, so
// undoing it cannot undo an edit another uah made meanwhile.
func SaveSetting(ctx context.Context, in Inputs, key string, value any) error {
	unlock, err := tomledit.Lock(in.ConfigPath)
	if err != nil {
		return err // Lock names the file
	}
	defer unlock()
	before, mode, err := tomledit.Read(in.ConfigPath)
	if err != nil {
		return err // Read names the file
	}
	if err := config.SetValue(in.ConfigPath, key, value); err != nil {
		return err // SetValue names the file
	}
	in.SessionRef = ""
	if _, err := Inspect(ctx, in); err != nil {
		if rerr := tomledit.Write(in.ConfigPath, before, mode); rerr != nil {
			return fmt.Errorf("%w; restoring the file also failed: %w", err, rerr)
		}

		return fmt.Errorf("not saved: %w", err)
	}

	return nil
}
