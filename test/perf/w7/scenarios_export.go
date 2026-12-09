package w7perf_test

// W7-03 export scenarios:
//   - CountExportRows precheck at the full 200k-row fixture scale;
//   - HTTP create of a CLASS export whose precheck is 100,000 rows (250 members x 400);
//   - the REAL worker generation path for that job (streamed CSV -> atomic file -> ZIP),
//     then a full download + byte-level verification: 250 entries, UTF-8 BOM + header,
//     exactly 100,000 data rows.
//
// The generation is timed and sampled for peak heap so "streaming" is evidence, not a
// claim: 100k rows must not be buffered as one blob.

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	ojdataapp "jufe-algo/internal/ojdata/app"
)

const (
	budgetExportPrecheck = 300 * time.Millisecond
	budgetExportCreate   = 500 * time.Millisecond
	budgetExportGenerate = 60 * time.Second
	budgetExportHeap     = 128 * 1024 * 1024
	exportIterations     = 20
	exportPrecheckIter   = 50
	exportCSVHeader      = "提交时间,平台,题号,题名,题目链接,状态"
	exportRowsExpected   = perfExportClass * perfSubmitsEach
	exportBOM            = "\xef\xbb\xbf"
)

type exportEvidence struct {
	JobID           string  `json:"job_id"`
	Status          string  `json:"status"`
	Rows            int64   `json:"rows"`
	Students        int     `json:"students"`
	Bytes           int64   `json:"bytes"`
	DurationMS      float64 `json:"duration_ms"`
	PeakHeapMB      float64 `json:"peak_heap_mb"`
	PeakHeapDeltaMB float64 `json:"peak_heap_delta_mb"`
	ZipEntries      int     `json:"zip_entries"`
	DataRows        int     `json:"data_rows"`
	BomFiles        int     `json:"bom_files"`
	HeaderFiles     int     `json:"header_files"`
	FileName        string  `json:"file_name"`
}

// measureExportPrecheck times CountExportRows over all 500 members (200k rows).
func (s *perfStack) measureExportPrecheck(ctx context.Context) scenarioResult {
	allUsers := append([]string(nil), s.Fixture.Users...)
	rows := int64(0)
	result := s.measureOp(ctx, "EXPORT", "export-count-precheck-200k", budgetExportPrecheck,
		exportPrecheckIter, 3, map[string]string{"members": "500"}, func() error {
			count, err := s.OJD.Export.CountExportRows(ctx, allUsers, ojdataapp.ExportQuery{})
			if err != nil {
				return err
			}
			if count != perfSubmissions {
				return fmt.Errorf("CountExportRows = %d, want %d", count, perfSubmissions)
			}
			rows = count
			return nil
		})
	if result.Extra == nil {
		result.Extra = map[string]string{}
	}
	result.Extra["rows"] = fmt.Sprintf("%d", rows)
	return result
}

// measureExportCreate creates 20 CLASS jobs (one per admin, so the 10/hour limit is
// not the thing under test) and returns the first job id for real generation.
func (s *perfStack) measureExportCreate(ctx context.Context, admins []sessionState) (scenarioResult, string) {
	client := s.newClient()
	body := fmt.Sprintf(`{"target_type":"CLASS","target_id":%q,"format":"CSV"}`, s.Fixture.Classes[0])
	jobIDs := make([]string, 0, exportIterations)
	durations := make([]time.Duration, 0, exportIterations)
	var failure string
	for i := 0; i < exportIterations; i++ {
		session := admins[i%len(admins)]
		start := time.Now()
		idempotencyKey := fmt.Sprintf("w7perf-%02d-%d", i, time.Now().UnixNano())
		status, raw, _, err := s.do(ctx, client, http.MethodPost, "/api/export-jobs", session.Cookie, session.CSRF,
			[]byte(body), map[string]string{"Idempotency-Key": idempotencyKey})
		elapsed := time.Since(start)
		if err != nil {
			failure = fmt.Sprintf("iteration %d: %v", i, err)
			break
		}
		if status != http.StatusAccepted {
			failure = fmt.Sprintf("iteration %d: status %d body %s", i, status, truncate(raw, 300))
			break
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &created); err != nil || created.ID == "" {
			failure = fmt.Sprintf("iteration %d: decode id: %v body %s", i, err, truncate(raw, 300))
			break
		}
		jobIDs = append(jobIDs, created.ID)
		durations = append(durations, elapsed)
	}
	result := scenarioResult{Group: "EXPORT", Name: "export-create-class250-100k", BudgetMS: milliseconds(budgetExportCreate),
		Extra: map[string]string{"students": "250", "precheck_rows": fmt.Sprintf("%d", exportRowsExpected)}, Failure: failure}
	if failure == "" {
		result = summarize("EXPORT", "export-create-class250-100k", budgetExportCreate, durations,
			map[string]string{"students": "250", "precheck_rows": fmt.Sprintf("%d", exportRowsExpected)})
	}
	if len(jobIDs) == 0 {
		return result, ""
	}
	return result, jobIDs[0]
}

// measureExportGeneration runs the real worker body once and verifies the artifact
// end to end (download over HTTP, ZIP structure, BOM + header, exact row count).
func (s *perfStack) measureExportGeneration(ctx context.Context, admin sessionState, jobID string) (scenarioResult, exportEvidence) {
	ev := exportEvidence{JobID: jobID}
	result := scenarioResult{Group: "EXPORT", Name: "export-generate-100k-rows", BudgetMS: milliseconds(budgetExportGenerate)}
	if jobID == "" {
		result.Failure = "no export job was created"
		return result, ev
	}
	sampler := newHeapSampler()
	start := time.Now()
	err := s.Export.Runner.Run(ctx, jobID)
	elapsed := time.Since(start)
	ev.DurationMS = milliseconds(elapsed)
	baseline, peak := sampler.stop()
	ev.PeakHeapMB = bytesToMB(peak)
	ev.PeakHeapDeltaMB = bytesToMB(peak - baseline)
	if err != nil {
		result.Failure = "worker: " + err.Error()
		return result, ev
	}
	if err := s.readExportJob(ctx, jobID, &ev); err != nil {
		result.Failure = "job row: " + err.Error()
		return result, ev
	}
	if err := s.verifyExportArtifact(ctx, admin, jobID, &ev); err != nil {
		result.Failure = "artifact: " + err.Error()
		return result, ev
	}
	extra := map[string]string{
		"rows": fmt.Sprintf("%d", ev.Rows), "students": fmt.Sprintf("%d", ev.Students),
		"bytes": fmt.Sprintf("%d", ev.Bytes), "zip_entries": fmt.Sprintf("%d", ev.ZipEntries),
		"data_rows": fmt.Sprintf("%d", ev.DataRows), "bom_files": fmt.Sprintf("%d", ev.BomFiles),
		"header_files": fmt.Sprintf("%d", ev.HeaderFiles), "peak_heap_mb": fmt.Sprintf("%.2f", ev.PeakHeapMB),
	}
	result = summarize("EXPORT", "export-generate-100k-rows", budgetExportGenerate, []time.Duration{elapsed}, extra)
	result.Pass = result.Pass && ev.PeakHeapMB <= bytesToMB(budgetExportHeap) &&
		ev.Rows == exportRowsExpected && ev.Students == perfExportClass &&
		ev.ZipEntries == perfExportClass && ev.DataRows == exportRowsExpected &&
		ev.BomFiles == perfExportClass && ev.HeaderFiles == perfExportClass
	return result, ev
}

func (s *perfStack) readExportJob(ctx context.Context, jobID string, ev *exportEvidence) error {
	var rows, bytesGenerated int64
	var students int
	var status, filePath string
	err := s.Pool.QueryRow(ctx, `SELECT status, rows, students, bytes, file_path
		FROM export.export_jobs WHERE id = $1::uuid`, jobID).Scan(&status, &rows, &students, &bytesGenerated, &filePath)
	if err != nil {
		return err
	}
	ev.Status, ev.Rows, ev.Students, ev.Bytes, ev.FileName = status, rows, students, bytesGenerated, filePath
	if status != "SUCCEEDED" {
		return fmt.Errorf("status = %s, want SUCCEEDED", status)
	}
	if rows != exportRowsExpected || students != perfExportClass {
		return fmt.Errorf("job row = rows %d students %d, want %d/%d", rows, students, exportRowsExpected, perfExportClass)
	}
	abs := filepathJoin(s.ExportDir, filePath)
	info, err := os.Stat(abs)
	if err != nil {
		return fmt.Errorf("stat artifact: %w", err)
	}
	ev.Bytes = info.Size()
	if bytesGenerated != info.Size() {
		return fmt.Errorf("bytes column = %d, file = %d", bytesGenerated, info.Size())
	}
	return nil
}

func (s *perfStack) verifyExportArtifact(ctx context.Context, admin sessionState, jobID string, ev *exportEvidence) error {
	client := s.newClient()
	status, raw, header, err := s.do(ctx, client, http.MethodGet, "/api/export-jobs/"+jobID+"/file", admin.Cookie, "", nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("download status %d body %s", status, truncate(raw, 300))
	}
	if got := header.Get("Content-Type"); got != "application/zip" {
		return fmt.Errorf("content-type = %q", got)
	}
	if int64(len(raw)) != ev.Bytes {
		return fmt.Errorf("downloaded %d bytes, job row %d", len(raw), ev.Bytes)
	}
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return fmt.Errorf("open zip: %w", err)
	}
	ev.ZipEntries = len(reader.File)
	dataRows := 0
	for _, entry := range reader.File {
		if strings.Contains(entry.Name, "/") {
			return fmt.Errorf("zip entry has a directory: %q", entry.Name)
		}
		file, err := entry.Open()
		if err != nil {
			return err
		}
		payload, err := io.ReadAll(file)
		_ = file.Close()
		if err != nil {
			return err
		}
		if strings.HasPrefix(string(payload), exportBOM) {
			ev.BomFiles++
		}
		text := strings.TrimPrefix(string(payload), exportBOM)
		lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		if len(lines) > 0 && lines[0] == exportCSVHeader {
			ev.HeaderFiles++
		}
		for _, line := range lines[1:] {
			if strings.TrimSpace(line) != "" {
				dataRows++
			}
		}
	}
	ev.DataRows = dataRows
	return nil
}

func filepathJoin(dir, rel string) string {
	if rel == "" {
		return dir
	}
	return dir + string(os.PathSeparator) + strings.ReplaceAll(rel, "/", string(os.PathSeparator))
}

type heapSampler struct {
	stopCh chan struct{}
	done   chan struct{}
	peak   uint64
	base   uint64
}

func newHeapSampler() *heapSampler {
	s := &heapSampler{stopCh: make(chan struct{}), done: make(chan struct{})}
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	s.base = stats.HeapAlloc
	s.peak = s.base
	go func() {
		defer close(s.done)
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-s.stopCh:
				return
			case <-ticker.C:
				var current runtime.MemStats
				runtime.ReadMemStats(&current)
				if current.HeapAlloc > s.peak {
					s.peak = current.HeapAlloc
				}
			}
		}
	}()
	return s
}

func (s *heapSampler) stop() (baseline, peak uint64) {
	close(s.stopCh)
	<-s.done
	return s.base, s.peak
}

func bytesToMB(value uint64) float64 { return float64(value) / (1024 * 1024) }
