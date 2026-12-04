package platform

import (
	"database/sql"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"baiz/internal/traffic"
)

func TestCustomPageProofRequiresDeliveryReceiptAndIndependentConfirmation(t *testing.T) {
	for _, mode := range []string{"valid", "partial", "partial-confirmed", "partial-foreign", "http-confirmation", "http-identity", "http-wrong-credential", "http-rejected", "foreign-task", "foreign-run", "foreign-attempt", "no-delivery", "wrong-browser", "no-page-load", "old-receipt", "baseline-only", "no-marker", "wrong-value", "self-confirmation", "failed-confirmation", "old-confirmation", "uncited", "ambiguous-case", "wrong-case", "no-placeholder", "required-control"} {
		t.Run(mode, func(t *testing.T) {
			h := newHostFixture(t)
			stamp := time.Now().UTC()
			ts := func(n int) string { return stamp.Add(time.Duration(n) * time.Millisecond).Format(time.RFC3339Nano) }
			a := ValidationAttempt{ID: "custom-attempt", RunID: h.run.ID, FindingID: "custom-candidate", Status: "running", StartedAt: ts(0)}
			p := ProbeRecord{ID: "custom-probe", ProjectID: h.t.ProjectID, TaskID: h.t.ID, RunID: a.RunID, AttemptID: a.ID, HarmToken: "unique-host-harm-token", Cases: []ProbeCase{{ID: "custom", URL: "http://127.0.0.1:12345/probe/case/custom", HTML: "fetch('__BAIZ_HARM_TOKEN__')"}}}
			ui := uiAction{ID: "custom-delivery", ProjectID: h.t.ProjectID, TaskID: h.t.ID, RunID: a.RunID, Action: "open_url", TargetPackage: "com.android.chrome", ProbeID: p.ID, URL: p.Cases[0].URL, Status: "completed", CreatedAt: ts(1)}
			loaded := ProbeEvent{ID: "custom-loaded", ProjectID: h.t.ProjectID, TaskID: h.t.ID, RunID: a.RunID, AttemptID: a.ID, ProbeID: p.ID, CaseID: "custom", Kind: "page_loaded", Proof: "server_observed", CreatedAt: ts(2)}
			receipt := loaded
			receipt.ID, receipt.Kind, receipt.CreatedAt = "custom-receipt", "page_request", ts(3)
			receipt.Data = "POST /receiver\n" + p.HarmToken + " synthetic-account-token"
			exit := 0
			command := CommandObservation{ID: "custom-confirm", RunID: a.RunID, Command: "synthetic read-only identity confirmation", Output: "accepted synthetic-account-token for fixture account", ExitCode: &exit, CreatedAt: ts(4)}
			proof := &ValidationProof{Kind: "custom_page", ProbeID: p.ID, CaseID: "custom", DeliveryEvidenceID: ui.ID, RequestEvidenceID: receipt.ID, ConfirmationEvidenceIDs: []string{command.ID}, ReceivedValue: "synthetic-account-token"}
			switch mode {
			case "partial", "partial-confirmed", "partial-foreign":
				proof.ConfirmationEvidenceIDs = nil
				if mode == "partial-foreign" {
					receipt.AttemptID = "foreign"
				}
			case "foreign-task":
				receipt.TaskID = "foreign"
			case "foreign-run":
				receipt.RunID = "foreign"
			case "foreign-attempt":
				receipt.AttemptID = "foreign"
			case "no-delivery":
				ui.Status = "uncertain"
			case "wrong-browser":
				ui.TargetPackage = "com.android.intentresolver"
			case "no-page-load":
				loaded.Kind = "canary_echo"
			case "old-receipt":
				receipt.CreatedAt = ts(-1)
			case "baseline-only":
				receipt.Kind = "canary_echo"
			case "no-marker":
				receipt.Data = "synthetic-account-token"
			case "wrong-value":
				proof.ReceivedValue = "different-account-token"
			case "self-confirmation":
				proof.ConfirmationEvidenceIDs = []string{receipt.ID}
			case "failed-confirmation":
				exit = 1
			case "old-confirmation":
				command.CreatedAt = ts(0)
			case "ambiguous-case":
				receipt.CaseID = ""
				p.Cases = append(p.Cases, ProbeCase{ID: "other"})
			case "wrong-case":
				receipt.CaseID = "other"
			case "no-placeholder":
				p.Cases[0].HTML = "ordinary static page"
			case "required-control":
				p.Cases = append(p.Cases, ProbeCase{ID: "required-control", Required: true, Call: &ProbeCall{Bridge: "fixture", Method: "readOnly"}})
			}
			h.t.ValidationAttempts = []ValidationAttempt{a}
			h.t.Validation.Candidates = []ValidationCandidate{{FindingID: a.FindingID, Status: "running", AttemptID: a.ID}}
			if mode == "partial-confirmed" {
				h.t.Findings = []Finding{{ID: a.FindingID, Verdict: "verified_dynamic", DynamicValidation: &DynamicValidation{Status: "verified", Detail: "previously confirmed", EvidenceIDs: []string{"old-proof"}}}}
			}
			h.t.Commands = append(h.t.Commands, command)
			if err := h.rt.store.transaction(func(tx *sql.Tx) error {
				if err := save(tx, "probe_server", p.ID, p); err != nil {
					return err
				}
				if err := save(tx, "device_ui_action", ui.ID, ui); err != nil {
					return err
				}
				if err := save(tx, "probe_event", loaded.ID, loaded); err != nil {
					return err
				}
				if err := save(tx, "probe_event", receipt.ID, receipt); err != nil {
					return err
				}
				return save(tx, "task", h.t.ID, h.t)
			}); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(mode, "http-") {
				flow := traffic.Exchange{ID: "custom-http-confirm", StartedAt: ts(4), Method: "GET", Host: "example.test", Path: "/identity", URL: "https://example.test/identity", Scheme: "https", State: "completed", Status: 200, Request: traffic.Message{Protocol: "HTTP/1.1"}, Response: traffic.Message{Body: []byte(`{"token":"synthetic-account-token"}`), ReadComplete: true}}
				if mode != "http-confirmation" {
					flow.Request.Headers = map[string][]string{"Authorization": {"Bearer synthetic-account-token"}}
					flow.Response.Body = []byte(`{"id":"owned-fixture-account"}`)
					proof.ConfirmationValue = "owned-fixture-account"
					if mode == "http-wrong-credential" {
						flow.Request.Headers = map[string][]string{"Authorization": {"Bearer unrelated-account-token"}}
					}
					if mode == "http-rejected" {
						flow.Status = 401
					}
				}
				if err := h.rt.store.saveTraffic(TrafficCapture{ProjectID: h.t.ProjectID, TaskID: h.t.ID, RunID: a.RunID}, flow); err != nil {
					t.Fatal(err)
				}
				proof.ConfirmationEvidenceIDs = []string{flow.ID}
			}
			refs := append([]string{ui.ID, receipt.ID}, proof.ConfirmationEvidenceIDs...)
			if mode == "partial" {
				// The proof identifies its own references even if the model forgets
				// to repeat them in evidence_ids; the host must validate each one.
				refs = nil
			}
			if mode == "uncited" {
				refs = refs[:1]
			}
			status := "reproduced"
			if strings.HasPrefix(mode, "partial") {
				status = "unverified"
			}
			response := h.call(t, "/api/internal/work/validation_record", map[string]any{"finding_id": a.FindingID, "attempt_id": a.ID, "status": status, "detail": "controlled custom page observation", "evidence_ids": refs, "proof": proof})
			valid := mode == "valid" || mode == "partial" || mode == "partial-confirmed" || mode == "uncited" || mode == "http-confirmation" || mode == "http-identity"
			if (response.Code == 200) != valid {
				t.Fatalf("status=%d %s", response.Code, response.Body.String())
			}
			current, err := h.rt.store.Task(h.t.ID)
			if err != nil {
				t.Fatal(err)
			}
			if valid && (current.ValidationAttempts[0].Proof == nil || current.Validation.Candidates[0].Status != status) {
				t.Fatal("proof lost on persistence")
			}
			if mode == "partial-confirmed" && (len(current.Findings) != 1 || current.Findings[0].DynamicValidation.Status != "verified" || current.Findings[0].DynamicValidation.Detail != "previously confirmed") {
				t.Fatal("partial observation overwrote earlier confirmed finding", current.Findings)
			}
			if mode != "partial-confirmed" && len(current.Findings) != 0 {
				t.Fatal("receipt alone promoted impact")
			}
			if mode == "partial" {
				if current.ValidationAttempts[0].Proof.PageEvidenceID != loaded.ID {
					t.Fatal("partial page receipt not retained")
				}
				for _, ref := range []string{ui.ID, loaded.ID, receipt.ID} {
					if !slices.Contains(current.ValidationAttempts[0].EvidenceIDs, ref) {
						t.Fatalf("host omitted proof reference %s", ref)
					}
				}
				response = h.call(t, "/api/internal/work/validation_record", map[string]any{"finding_id": a.FindingID, "attempt_id": a.ID, "status": "reproduced", "detail": "no confirmation", "evidence_ids": refs, "proof": proof})
				if response.Code == 200 {
					t.Fatal("partial receipt alone became reproduction")
				}
				originalValue := proof.ReceivedValue
				proof.ReceivedValue = "different-credential"
				proof.ConfirmationEvidenceIDs = []string{command.ID}
				response = h.call(t, "/api/internal/work/validation_record", map[string]any{"finding_id": a.FindingID, "attempt_id": a.ID, "status": "reproduced", "detail": "changed value", "evidence_ids": append(refs, command.ID), "proof": proof})
				if response.Code == 200 {
					t.Fatal("supplement changed received value")
				}
				proof.ReceivedValue = originalValue
				proof.ConfirmationEvidenceIDs = []string{command.ID}
				refs = append(refs, command.ID)
				response = h.call(t, "/api/internal/work/validation_record", map[string]any{"finding_id": a.FindingID, "attempt_id": a.ID, "status": "reproduced", "detail": "independent confirmation added", "evidence_ids": refs, "proof": proof})
				if response.Code != 200 {
					t.Fatalf("cannot supplement existing attempt: %d %s", response.Code, response.Body.String())
				}
				current, err = h.rt.store.Task(h.t.ID)
				if err != nil {
					t.Fatal(err)
				}
				if len(current.ValidationAttempts) != 1 || current.Validation.Candidates[0].Status != "reproduced" {
					t.Fatal("supplement did not preserve attempt", current.Validation)
				}
			}
			if valid && mode != "partial-confirmed" {
				review := GoalReview{GoalHash: taskGoalHash(current), Status: "continue", Summary: "合成影响已确认，剩余覆盖另行处理", Criteria: []GoalCriterion{{Requirement: "合成凭证影响", Status: "met", Detail: "受控投递、接收和独立归属核对", EvidenceIDs: []string{receipt.ID}, Kind: "impact", Outcome: "exploitable", ImpactCategory: "account_takeover"}}, NextActions: []string{"完成其他覆盖"}}
				queue := h.q
				if err := h.rt.store.transaction(func(tx *sql.Tx) error {
					if err := applyGoalReviewTx(tx, &current, &queue, h.run, &review, "performed"); err != nil {
						return err
					}
					if err := h.rt.store.freezeConfirmedTx(tx, current); err != nil {
						return err
					}
					archives, err := list[EvidenceArchive](tx, "evidence_archive")
					if err != nil {
						return err
					}
					found := false
					for _, archive := range archives {
						for _, item := range archive.Items {
							if item.Kind == "validation_proof" && strings.Contains(string(item.Metadata), "page_loaded") {
								found = true
							}
						}
					}
					if !found {
						t.Fatal("custom proof and page origin not frozen")
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if !valid && current.Validation.Candidates[0].Status != "running" {
				t.Fatal("rejected evidence mutated candidate")
			}
		})
	}
}

func TestCustomPageReplacesHostMarkerOnlyWhenExplicit(t *testing.T) {
	h := newHostFixture(t)
	a := ValidationAttempt{ID: "placeholder-attempt", RunID: h.run.ID, Status: "running", StartedAt: now()}
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) { task.ValidationAttempts = []ValidationAttempt{a} })
	p, err := h.rt.startProbe(h.sess, probeStartInput{RequestID: "placeholder-page", AttemptID: a.ID, Cases: []ProbeCase{{ID: "page", Path: "/custom", HTML: "<pre>__BAIZ_HARM_TOKEN__</pre>"}}})
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.Get(p.Cases[0].URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	page := string(raw)
	if !strings.Contains(page, p.HarmToken) || strings.Contains(page, "__BAIZ_HARM_TOKEN__") {
		t.Fatal("host marker not substituted")
	}
}
