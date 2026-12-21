package usage

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/kernel"
)

// Purpose groups model attempts, including ones that returned no usage.
// Missing usage and unpriced usage are neither free nor provider measurements.
type Purpose struct {
	Name       string  `json:"name"`
	Calls      int     `json:"calls"`
	Failed     int     `json:"failed"`
	Unknown    int     `json:"unknown"`
	Estimated  int     `json:"estimated"`
	Unpriced   int     `json:"unpriced"`
	Tokens     int     `json:"tokens"`
	CacheRead  int     `json:"cacheRead"`
	CacheWrite int     `json:"cacheWrite"`
	SpentUSD   float64 `json:"spentUsd"`
}

// Publish only durable receipts so the incremental profile and a later
// replay of the monthly log agree.
var extraRecorded = kernel.NewEmit[llm.ExtraCall]("usage/extra-recorded")

// Auxiliary attempts have no message to attach to. Keep the metadata outside
// session logs: billing must never create a conversation, affect rewind or
// wake an agent. Use a monthly file so reads cover only the reporting window.
func (s *Service) record(call llm.ExtraCall) error {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	dir := filepath.Join(s.agents.Root(), "usage")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, call.Time.UTC().Format("2006-01")+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	// A crash may leave the final record incomplete or missing just its
	// newline. Preserve any valid JSON and isolate an invalid tail.
	info, err := f.Stat()
	if err == nil && info.Size() > 0 {
		var last [1]byte
		if _, err = f.ReadAt(last[:], info.Size()-1); err == nil && last[0] != '\n' {
			_, err = f.WriteString("\n")
		}
	}
	if err == nil {
		err = json.NewEncoder(f).Encode(call)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	s.mu.Lock()
	s.cached = nil
	s.mu.Unlock()
	return err
}

func (s *Service) extras(from time.Time, visit func(llm.ExtraCall)) {
	dir := filepath.Join(s.agents.Root(), "usage")
	months, _ := os.ReadDir(dir)
	first, last := from.UTC().Format("2006-01"), time.Now().UTC().Format("2006-01")
	for _, entry := range months {
		m, err := time.Parse("2006-01.jsonl", entry.Name())
		if err != nil || !entry.Type().IsRegular() {
			continue
		}
		month := m.Format("2006-01")
		if month < first || month > last {
			continue
		}
		f, err := os.Open(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		seen := make(map[string]bool)
		readExtras(f, func(call llm.ExtraCall) {
			if seen[call.ID] || call.Time.Before(from) || call.Time.UTC().Format("2006-01") != month {
				return
			}
			seen[call.ID] = true
			visit(call)
		})
		f.Close()
	}
}

// Bound memory for corrupted lines while continuing past them. ReadLine
// splits oversized data into fragments without stopping at Scanner's limit.
func readExtras(src io.Reader, visit func(llm.ExtraCall)) {
	const maxReceipt = 1 << 20
	r := bufio.NewReader(src)
	var line []byte
	oversize := false
	for {
		part, more, err := r.ReadLine()
		if err != nil {
			return
		}
		if len(line)+len(part) > maxReceipt {
			oversize = true
		}
		if !oversize {
			line = append(line, part...)
		}
		if more {
			continue
		}
		var call llm.ExtraCall
		if !oversize && json.Unmarshal(line, &call) == nil && call.ID != "" {
			visit(call)
		}
		line, oversize = line[:0], false
	}
}
