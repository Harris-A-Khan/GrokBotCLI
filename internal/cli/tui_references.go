package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"gb/internal/api"
)

// Start is a byte offset in the untrimmed draft. Only explicit picker choices
// carry IDs or authorize uploads, even when identical text appears elsewhere.
type chatReference struct {
	Start           int
	Kind, ID, Label string
	Root            string `json:",omitempty"`
}

func (r chatReference) token() string { return "@" + r.Label }

func (r chatReference) valid(s string) bool {
	end := r.Start + len(r.token())
	if r.Start < 0 || r.Start > len(s) || !strings.HasPrefix(s[r.Start:], r.token()) {
		return false
	}
	before, _ := utf8.DecodeLastRuneInString(s[:r.Start])
	after, _ := utf8.DecodeRuneInString(s[end:])
	return (r.Start == 0 || unicode.IsSpace(before)) && (end == len(s) || unicode.IsSpace(after) || strings.ContainsRune(",.;:!?)]}", after))
}

// Preserve references wholly before or after an edit. Editing a chip turns it
// back into ordinary text so a changed filename can never upload the old file.
func editedReferences(old, next string, refs []chatReference) []chatReference {
	if len(refs) == 0 {
		return nil
	}
	left, right := 0, 0
	for left < len(old) && left < len(next) && old[left] == next[left] {
		left++
	}
	for right < len(old)-left && right < len(next)-left && old[len(old)-1-right] == next[len(next)-1-right] {
		right++
	}
	var result []chatReference
	for _, r := range refs {
		if r.Start >= len(old)-right {
			r.Start += len(next) - len(old)
		} else if r.Start+len(r.token()) > left {
			continue
		}
		if r.valid(next) {
			result = append(result, r)
		}
	}
	return result
}

// The desktop composer sends a plain prompt plus a serialized editor document.
func (d chatDraft) richText() string {
	type node struct {
		Type    string            `json:"type"`
		Text    string            `json:"text,omitempty"`
		Attrs   map[string]string `json:"attrs,omitempty"`
		Content []node            `json:"content,omitempty"`
	}
	doc := node{Type: "doc"}
	p := node{Type: "paragraph"}
	add := func(s string) {
		for i, line := range strings.Split(s, "\n") {
			if i > 0 {
				doc.Content = append(doc.Content, p)
				p = node{Type: "paragraph"}
			}
			if line != "" {
				p.Content = append(p.Content, node{Type: "text", Text: line})
			}
		}
	}
	start := len(d.Text) - len(strings.TrimLeftFunc(d.Text, unicode.IsSpace))
	end := len(strings.TrimRightFunc(d.Text, unicode.IsSpace))
	found := false
	for _, r := range d.Refs {
		if r.Kind == "file" || r.Start < start || !r.valid(d.Text) {
			continue
		}
		add(d.Text[start:r.Start])
		typ := "mention"
		if r.Kind == "mcp" {
			typ = "workflowReference"
		}
		p.Content = append(p.Content, node{Type: typ, Attrs: map[string]string{"id": r.ID, "label": r.Label}})
		start = r.Start + len(r.token())
		found = true
	}
	if !found {
		return ""
	}
	add(d.Text[start:end])
	doc.Content = append(doc.Content, p)
	b, _ := json.Marshal(doc)
	return string(b)
}

type chatUploader interface {
	UploadStream(context.Context, string, string, io.Reader, int64) (string, error)
}

func (r chatReference) upload(ctx context.Context, client chatClient, bot string) (string, error) {
	root, err := os.Getwd()
	if err != nil || root != r.Root || !filepath.IsLocal(r.Label) {
		return "", fmt.Errorf("reselect @%s from the current folder", r.Label)
	}
	path := filepath.Join(root, r.Label)
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	base, err := filepath.EvalSymlinks(root)
	if err != nil || real != filepath.Join(base, r.Label) {
		return "", fmt.Errorf("cannot attach symlink @%s", r.Label)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("not a regular file: %s", r.Label)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return "", fmt.Errorf("file changed: %s", r.Label)
	}
	uploader, ok := client.(chatUploader)
	if !ok {
		return "", fmt.Errorf("file uploads unavailable")
	}
	return uploader.UploadStream(ctx, bot, filepath.Base(path), io.LimitReader(f, current.Size()), current.Size())
}

func (d chatDraft) sendOptions(ctx context.Context, client chatClient, bot string, demo bool) (api.SendOpts, error) {
	opts := api.SendOpts{ClientNonce: d.Nonce, RichText: d.richText()}
	seen := map[string]bool{}
	for _, r := range d.Refs {
		if demo || r.Kind != "file" || seen[r.Label] || !r.valid(d.Text) {
			continue
		}
		path, err := r.upload(ctx, client, bot)
		if err != nil {
			return opts, fmt.Errorf("Upload failed: %w", err)
		}
		seen[r.Label] = true
		opts.AttachmentPaths = append(opts.AttachmentPaths, path)
		opts.AttachmentNames = append(opts.AttachmentNames, filepath.Base(r.Label))
	}
	return opts, nil
}
