// SPDX-License-Identifier: AGPL-3.0-or-later

// Package llm talks to the language model that adds its analysis to the Assistant's
// answers: a model server the station reaches (Ollama, LM Studio, llama.cpp's
// llama-server, vLLM), through the OpenAI chat API.
package llm

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// Status is the model server as the Assistant sees it.
type Status struct {
	State  string   `json:"state"` // off | loading | ready | unreachable | nomodel
	Model  string   `json:"model,omitempty"`
	Error  string   `json:"error,omitempty"`
	Models []string `json:"models,omitempty"` // a server's models (Remote)
}

// Message is one turn of the conversation.
type Message struct {
	Role    string `json:"role"` // system | user | assistant
	Content string `json:"content"`
}

// ErrNotReady: the model server is not set up, or does not answer.
var ErrNotReady = errors.New("the assistant is not ready")

// ReadStream reads an OpenAI style event stream of chat chunks and calls each with their text,
// without the reasoning a thinking model may put between <think> and </think>.
func ReadStream(r io.Reader, each func(string) error) error {
	var f thinkFilter
	defer func() { _ = f.flush(each) }()
	return readStream(r, func(t string) error { return f.add(t, each) })
}

// thinkFilter drops <think>…</think> from a stream whose tags may arrive cut in pieces.
type thinkFilter struct {
	in   bool
	held string // the start of what may be a tag
}

func (f *thinkFilter) add(t string, each func(string) error) error {
	t = f.held + t
	f.held = ""
	var out strings.Builder
	for t != "" {
		tag := "<think>"
		if f.in {
			tag = "</think>"
		}
		i := strings.Index(t, tag)
		if i < 0 {
			// Hold back an end that could be the tag's beginning.
			keep := 0
			for n := min(len(tag)-1, len(t)); n > 0; n-- {
				if strings.HasPrefix(tag, t[len(t)-n:]) {
					keep = n
					break
				}
			}
			if !f.in {
				out.WriteString(t[:len(t)-keep])
			}
			f.held = t[len(t)-keep:]
			break
		}
		if !f.in {
			out.WriteString(t[:i])
		}
		t = t[i+len(tag):]
		if f.in {
			t = strings.TrimLeft(t, "\n")
		}
		f.in = !f.in
	}
	if out.Len() == 0 {
		return nil
	}
	return each(out.String())
}

func (f *thinkFilter) flush(each func(string) error) error {
	if f.held == "" || f.in {
		return nil
	}
	h := f.held
	f.held = ""
	return each(h)
}

func readStream(r io.Reader, each func(string) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			return nil
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if chunk.Error != nil {
			return errors.New(chunk.Error.Message)
		}
		for _, c := range chunk.Choices {
			if c.Delta.Content != "" {
				if err := each(c.Delta.Content); err != nil {
					return err
				}
			}
		}
	}
	return sc.Err()
}
