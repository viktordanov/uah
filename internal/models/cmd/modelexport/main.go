// Command modelexport prints provider metadata before cache or bundle lookup.
// It accepts an approved, saved ModelsResponse or an explicit live request.
package main

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/viktordanov/uah/internal/models"
)

func main() {
	live := flag.Bool("live", false, "fetch OpenAI Codex models for the current login")
	from := flag.String("from", "", "read a saved OpenAI Codex models response")
	flag.Parse()
	if flag.NArg() != 0 || *live == (*from != "") {
		flag.Usage()
		os.Exit(2)
	}
	if err := export(*from, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func export(from string, out io.Writer) error {
	if from != "" {
		b, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		var response struct {
			Models []json.RawMessage `json:"models"`
		}
		if err := jsonv2.Unmarshal(b, &response); err != nil {
			return err
		}
		list, err := models.ParseCodex(b)
		if err != nil {
			return err
		}

		if len(list) != len(response.Models) {
			return errors.New("provider response contains a missing model ID")
		}

		return write(out, list)
	}
	src, err := models.NewSource(models.ProviderCodex, "", os.Getenv)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), models.RefreshTimeout)
	defer cancel()

	return fetch(ctx, src, out)
}

func fetch(ctx context.Context, src models.Source, out io.Writer) error {
	result, err := src.Fetch(ctx, "")
	if err != nil {
		return err
	}
	if result.NotModified {
		return errors.New("provider returned no new catalog")
	}

	return write(out, result.Models)
}

func write(out io.Writer, list []models.Model) error {
	if len(list) == 0 {
		return errors.New("empty provider catalog")
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)

	return enc.Encode(struct {
		Provider string         `json:"provider"`
		Models   []models.Model `json:"models"`
	}{models.ProviderCodex, list})
}
