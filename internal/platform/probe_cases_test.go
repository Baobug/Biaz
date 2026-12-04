package platform

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func TestProbeCasesRunReadOnlyCallbackAndKeepEvidenceBound(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	h := newHostFixture(t)
	attempt := ValidationAttempt{ID: "attempt-current", RunID: h.run.ID, Status: "running", StartedAt: now()}
	mutateTask(t, h.rt.store, h.t.ID, func(t *Task) {
		t.ValidationAttempts = []ValidationAttempt{attempt, {ID: "other-attempt", RunID: h.run.ID, Status: "running", StartedAt: attempt.StartedAt}}
	})
	input := probeStartInput{RequestID: "case-matrix", AttemptID: attempt.ID, Bridges: []string{"biliInject", "bilikfc"}, Cases: []ProbeCase{
		{ID: "base", Path: "/page", Call: &ProbeCall{Bridge: "biliInject", Method: "getVersion", MatchField: "code", MatchValue: "0"}},
		{ID: "path", Path: "/page/www.bilibili.com", Call: &ProbeCall{Bridge: "biliInject", Method: "getVersion", MatchField: "code", MatchValue: "0"}},
	}}
	probe, err := h.rt.startProbe(h.sess, input)
	if err != nil {
		t.Fatal(err)
	}
	if probe.WaitSeconds < 40 || len(probe.Cases) != 2 {
		t.Fatal(probe)
	}
	var refs []string
	for _, c := range probe.Cases {
		// Execute the exact generated JS against a synthetic read-only bridge.
		// The other bridge never appears; it must not prevent the known call.
		// Yield each simulated poll to the event loop. A zero-delay timer still
		// consumes a clock tick on Windows, multiplied by every poll in this test.
		script := `const vm=require('node:vm');(async()=>{const page=await(await fetch(process.argv[1])).text();const js=page.match(/<script>([\s\S]*)<\/script>/)[1];let completed;const done=new Promise(r=>completed=r);const window={biliInject:{getVersion(args){const cb=JSON.parse(args).callback;window[cb]({code:0,token:'MUST_NOT_LEAVE_CALLBACK'})}}};const state={};const document={getElementById(){return state}};let final='';Object.defineProperty(state,'textContent',{set(v){final=v;if(v.includes('BAIZ_CASE_COMPLETE')||v.includes('BAIZ_PROBE_ERROR'))completed()}});vm.runInNewContext(js,{window,document,fetch:(u,args)=>fetch(new URL(u,process.argv[1]),args),setTimeout:(f,ms)=>ms===100?setImmediate(f):setTimeout(f,ms),clearTimeout});
		let completionTimer;await Promise.race([done,new Promise((_,reject)=>{completionTimer=setTimeout(()=>reject(Error('probe completion timeout')),10000)})]);clearTimeout(completionTimer);if(!final.includes('BAIZ_CASE_COMPLETE'))throw Error(final)})().catch(e=>{console.error(e);process.exitCode=1})`
		out, err := exec.Command(node, "-e", script, c.URL).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
	}
	var events []ProbeEvent
	if err = h.rt.store.transaction(func(tx *sql.Tx) error { var e error; events, e = list[ProbeEvent](tx, "probe_event"); return e }); err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.ProbeID != probe.ID {
			continue
		}
		if e.CaseID == "" || e.PageID == "" || e.AttemptID != attempt.ID {
			t.Fatal("lost provenance", e)
		}
		if e.Kind == "jsapi_callback" {
			if e.Status != "matched" || !strings.Contains(e.Data, "MUST_NOT_LEAVE_CALLBACK") {
				t.Fatal(e)
			}
			refs = append(refs, e.ID)
		}
	}
	current, _ := h.rt.store.Task(h.t.ID)
	if len(refs) != 2 {
		t.Fatal(events)
	}
	if err = h.rt.store.transaction(func(tx *sql.Tx) error { return checkAttemptProbeRefs(tx, current, attempt, refs, "not_reproduced") }); err != nil {
		t.Fatal(err)
	}
	wrong := current.ValidationAttempts[1]
	if err = h.rt.store.transaction(func(tx *sql.Tx) error { return checkAttemptProbeRefs(tx, current, wrong, refs, "blocked") }); err == nil {
		t.Fatal("cross-attempt proof accepted with identical timestamp")
	}
	status := h.call(t, "/api/internal/probe/status", map[string]string{"id": probe.ID})
	if !strings.Contains(status.Body.String(), `"complete":true`) {
		t.Fatal(status.Body.String())
	}
	// Callback payloads are recorded verbatim (bounded) for contract review.
	raw, _ := json.Marshal(events)
	if !bytes.Contains(raw, []byte("MUST_NOT_LEAVE_CALLBACK")) {
		t.Fatal("callback payload missing from events")
	}
}

func TestProbeRejectsUnboundCallsAndIncompleteNegativeProof(t *testing.T) {
	h := newHostFixture(t)
	in := probeStartInput{RequestID: "unbound", Bridges: []string{"biliInject"}, Cases: []ProbeCase{{ID: "one", Path: "/page", Call: &ProbeCall{Bridge: "biliInject", Method: "getAllSupport"}}}}
	if _, err := h.rt.startProbe(h.sess, in); err == nil {
		t.Fatal("unbound call accepted")
	}
	a := ValidationAttempt{ID: "attempt-probe", RunID: h.run.ID, Status: "running", StartedAt: now()}
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) { task.ValidationAttempts = []ValidationAttempt{a} })
	in.AttemptID = a.ID
	p, err := h.rt.startProbe(h.sess, in)
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.Get(p.Cases[0].URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatal(r.StatusCode)
	}
	nonce := regexp.MustCompile(`nonce=("[^"]+")`).FindSubmatch(body)
	if len(nonce) != 2 {
		t.Fatal(string(body))
	}
	var n string
	json.Unmarshal(nonce[1], &n)
	send := func(caseID, kind, status string) int {
		raw, _ := json.Marshal(map[string]string{"case_id": caseID, "nonce": n, "marker": p.HarmToken, "kind": kind, "bridge": "biliInject", "status": status})
		r, e := http.Post(strings.TrimSuffix(p.URL, "/page")+"/beacon", "application/json", bytes.NewReader(raw))
		if e != nil {
			t.Fatal(e)
		}
		defer r.Body.Close()
		return r.StatusCode
	}
	if send("one", "jsapi_callback", "observed") != 403 {
		t.Fatal("callback before call accepted")
	}
	if send("other", "jsapi_call", "started") == 204 {
		t.Fatal("nonce crossed cases")
	}
	if send("one", "jsapi_call", "started") != 204 {
		t.Fatal("call refused")
	}
	if send("one", "jsapi_result", "callback_timeout") != 204 {
		t.Fatal("timeout refused")
	}
	current, _ := h.rt.store.Task(h.t.ID)
	if e := h.rt.store.transaction(func(tx *sql.Tx) error { return checkAttemptProbeRefs(tx, current, a, nil, "not_reproduced") }); e == nil {
		t.Fatal("absence of callback treated as gate rejection")
	}
	invalid := []ProbeCase{{ID: "same", Path: "/a/../b"}}
	if normalizeProbeCases(&probeStartInput{Cases: invalid}) == nil {
		t.Fatal("invalid route accepted")
	}
}

func TestUniversalProbeDispatchesActualReadOnlyAPIAndRestoresCallback(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	h := newHostFixture(t)
	attempt := ValidationAttempt{ID: "attempt-dispatch", RunID: h.run.ID, Status: "running", StartedAt: now()}
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) { task.ValidationAttempts = []ValidationAttempt{attempt} })
	in := probeStartInput{RequestID: "dispatch", AttemptID: attempt.ID, Bridges: []string{"biliInject"}, Cases: []ProbeCase{{ID: "real-contract", Path: "/page/www.bilibili.com", Call: &ProbeCall{Bridge: "biliInject", Method: "global.getAllSupport", Mode: "bili_universal"}}}}
	p, err := h.rt.startProbe(h.sess, in)
	if err != nil {
		t.Fatal(err)
	}
	script := `const vm=require('node:vm');(async()=>{
 const page=await(await fetch(process.argv[1])).text(),js=page.match(/<script>([\s\S]*)<\/script>/)[1];
 let forwarded=0,called=0,final='',finish;
 const done=new Promise(r=>finish=r),old=()=>forwarded++;
 const window={biliInject:{biliCallbackReceived:old,postMessage(raw){called++;const q=JSON.parse(raw);if(q.method!=='global.getAllSupport'||typeof q.data.callbackId!=='string')throw Error('incorrect dispatcher contract');this.biliCallbackReceived('unrelated-call',['ignore']);setTimeout(()=>this.biliCallbackReceived(q.data.callbackId,['global.getAllSupport','MUST_NOT_CAPTURE_PAYLOAD']),1)}}};
 const state={};Object.defineProperty(state,'textContent',{set(v){final=v;if(v.includes('BAIZ_CASE_COMPLETE')||v.includes('BAIZ_PROBE_ERROR'))finish()}});
 vm.runInNewContext(js,{window,document:{getElementById:()=>state},fetch:(u,args)=>fetch(new URL(u,process.argv[1]),args),setTimeout,clearTimeout});
 let completionTimer;await Promise.race([done,new Promise((_,reject)=>{completionTimer=setTimeout(()=>reject(Error('probe completion timeout')),2000)})]);clearTimeout(completionTimer);if(!final.includes('BAIZ_CASE_COMPLETE')||called!==1||forwarded!==1||window.biliInject.biliCallbackReceived!==old)throw Error('callback was not correlated/restored');
 })().catch(e=>{console.error(e);process.exitCode=1})`
	if out, err := exec.Command(node, "-e", script, p.Cases[0].URL).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	var events []ProbeEvent
	if err = h.rt.store.transaction(func(tx *sql.Tx) error { var e error; events, e = list[ProbeEvent](tx, "probe_event"); return e }); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, e := range events {
		if e.ProbeID == p.ID && e.Kind == "jsapi_callback" {
			count++
			if e.Status != "support_list" || e.AttemptID != attempt.ID || e.CaseID != "real-contract" || !strings.Contains(e.Data, "MUST_NOT_CAPTURE_PAYLOAD") {
				t.Fatal(e)
			}
		}
	}
	if count != 1 {
		t.Fatal("wrong callback ID was accepted", events)
	}
	raw, _ := json.Marshal(events)
	if !bytes.Contains(raw, []byte("MUST_NOT_CAPTURE_PAYLOAD")) {
		t.Fatal("callback payload missing from events")
	}
	// Any real bridge method dispatches verbatim; only non-identifier tokens
	// are rejected (payload is data inside JSON, never code).
	for _, method := range []string{"global.getAllSupport", "auth.getUserInfo", "net.request", "global.import"} {
		in.Cases[0].Call.Method = method
		if normalizeProbeCases(&in) != nil {
			t.Fatal("bridge method rejected", method)
		}
	}
	for _, method := range []string{"global.getAllSupport;evil()", "9foo", "a b", "", "x)y"} {
		in.Cases[0].Call.Method = method
		if normalizeProbeCases(&in) == nil {
			t.Fatal("unsafe method token accepted", method)
		}
	}
}

func TestPositiveProbeDoesNotRequireInconclusiveBaselineToCallback(t *testing.T) {
	h := newHostFixture(t)
	a := ValidationAttempt{ID: "attempt-positive", RunID: h.run.ID, Status: "running", StartedAt: now()}
	p := ProbeRecord{ID: "probe-pair", TaskID: h.t.ID, RunID: h.run.ID, AttemptID: a.ID, Cases: []ProbeCase{{ID: "base", Call: &ProbeCall{Bridge: "biliInject"}}, {ID: "variant", Call: &ProbeCall{Bridge: "biliInject"}}}}
	makeEvent := func(id, caseID, page, kind, status string) ProbeEvent {
		return ProbeEvent{ID: id, TaskID: h.t.ID, RunID: h.run.ID, ProbeID: p.ID, AttemptID: a.ID, CaseID: caseID, PageID: page, Bridge: "biliInject", Kind: kind, Status: status, CreatedAt: now()}
	}
	baseline := makeEvent("base-timeout", "base", "page-base", "jsapi_result", "callback_timeout")
	baseDone := makeEvent("base-done", "base", "page-base", "case_complete", "finished")
	callback := makeEvent("variant-callback", "variant", "page-variant", "jsapi_callback", "support_list")
	variantDone := makeEvent("variant-done", "variant", "page-variant", "case_complete", "finished")
	if err := h.rt.store.transaction(func(tx *sql.Tx) error {
		if err := save(tx, "probe_server", p.ID, p); err != nil {
			return err
		}
		for _, e := range []ProbeEvent{baseline, baseDone, callback, variantDone} {
			if err := save(tx, "probe_event", e.ID, e); err != nil {
				return err
			}
		}
		refs := []string{baseline.ID, callback.ID}
		if err := checkAttemptProbeRefs(tx, h.t, a, refs, "reproduced"); err != nil {
			t.Fatal("positive callback was blocked by unknown baseline", err)
		}
		if err := checkAttemptProbeRefs(tx, h.t, a, refs, "not_reproduced"); err == nil {
			t.Fatal("baseline timeout became negative proof")
		}
		if err := checkAttemptProbeRefs(tx, h.t, a, []string{baseline.ID}, "reproduced"); err == nil {
			t.Fatal("timeout-only result became positive")
		}
		if err := checkAttemptProbeRefs(tx, h.t, a, []string{callback.ID}, "reproduced"); err != nil {
			t.Fatal("optional baseline blocked complete positive proof", err)
		}
		p.Cases[0].Required = true
		if err := save(tx, "probe_server", p.ID, p); err != nil {
			return err
		}
		if err := checkAttemptProbeRefs(tx, h.t, a, []string{callback.ID}, "reproduced"); err == nil {
			t.Fatal("required control was skipped")
		}
		p.Cases[0].Required = false
		if err := save(tx, "probe_server", p.ID, p); err != nil {
			return err
		}
		variantDone.PageID = "other-page"
		if err := save(tx, "probe_event", variantDone.ID, variantDone); err != nil {
			return err
		}
		if err := checkAttemptProbeRefs(tx, h.t, a, refs, "reproduced"); err == nil {
			t.Fatal("mixed page instances completed a case")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestProbeServesCustomPagesAndRecordsEveryRequest(t *testing.T) {
	h := newHostFixture(t)
	a := ValidationAttempt{ID: "attempt-page", RunID: h.run.ID, Status: "running", StartedAt: now()}
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) { task.ValidationAttempts = []ValidationAttempt{a} })
	page := `<!doctype html><script>fetch('/ak?mid=143614212',{method:'POST',body:'EXFIL_PROOF'})</script>`
	p, err := h.rt.startProbe(h.sess, probeStartInput{RequestID: "custom-page", AttemptID: a.ID, Bridges: []string{"biliInject"}, Cases: []ProbeCase{
		{ID: "page", Path: "/www.bilibili.com/cred", HTML: page},
	}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.Get(p.Cases[0].URL)
	if err != nil {
		t.Fatal(err)
	}
	served, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || string(served) != page {
		t.Fatal("custom page not served verbatim", r.StatusCode, string(served))
	}
	base := strings.TrimSuffix(p.URL, "/page")
	if r, err = http.Post(base+"/ak?mid=143614212", "text/plain", strings.NewReader("EXFIL_PROOF")); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatal("attacker-style beacon rejected", r.StatusCode)
	}
	var events []ProbeEvent
	if err = h.rt.store.transaction(func(tx *sql.Tx) error { var e error; events, e = list[ProbeEvent](tx, "probe_event"); return e }); err != nil {
		t.Fatal(err)
	}
	requests := 0
	for _, e := range events {
		if e.ProbeID != p.ID || e.Kind != "page_request" {
			continue
		}
		requests++
		if e.Proof != "server_observed" || e.AttemptID != a.ID || !strings.Contains(e.Data, "EXFIL_PROOF") || !strings.Contains(e.Data, "/ak?mid=143614212") {
			t.Fatal("request not recorded as server-observed evidence", e)
		}
	}
	if requests != 1 {
		t.Fatal(events)
	}
	for _, bad := range []ProbeCase{
		{ID: "big", Path: "/x", HTML: strings.Repeat("a", 65537)},
		{ID: "utf", Path: "/x", HTML: "\xff\xfe"},
		{ID: "args", Path: "/x", Call: &ProbeCall{Bridge: "biliInject", Method: "net.uploadImage", Args: "{url:1}"}},
		{ID: "arr", Path: "/x", Call: &ProbeCall{Bridge: "biliInject", Method: "net.uploadImage", Args: "[1]"}},
		{ID: "late", Path: "/x", Call: &ProbeCall{Bridge: "biliInject", Method: "net.uploadImage", DelayMs: 20000}},
	} {
		if normalizeProbeCases(&probeStartInput{Cases: []ProbeCase{bad}}) == nil {
			t.Fatal("invalid case accepted", bad.ID)
		}
	}
}

func TestUniversalDirectMethodCallbacksAreObservedContract(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	h := newHostFixture(t)
	attempt := ValidationAttempt{ID: "attempt-direct", RunID: h.run.ID, Status: "running", StartedAt: now()}
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) { task.ValidationAttempts = []ValidationAttempt{attempt} })
	in := probeStartInput{RequestID: "direct-methods", AttemptID: attempt.ID, Bridges: []string{"biliInject"}, Cases: []ProbeCase{
		{ID: "csrf", Path: "/page/x.bilibili.com/csrf", Call: &ProbeCall{Bridge: "biliInject", Method: "net.getCsrf", Mode: "bili_universal"}},
		{ID: "userinfo", Path: "/page/x.bilibili.com/userinfo", Call: &ProbeCall{Bridge: "biliInject", Method: "account.getUserInfo", Mode: "bili_universal"}},
	}}
	p, err := h.rt.startProbe(h.sess, in)
	if err != nil {
		t.Fatal(err)
	}
	// Shape decides the class: an array is a capability/support list, an error
	// object is error_response, and any other real object is observed.
	script := `const vm=require('node:vm');(async()=>{
	 const page=await(await fetch(process.argv[1])).text(),js=page.match(/<script>([\s\S]*)<\/script>/)[1];
	 let completed,called=0,final='';
	 const done=new Promise(r=>completed=r);
	 const window={biliInject:{postMessage(raw){called++;const q=JSON.parse(raw),cb=q.data.callbackId;
	  const reply=q.method==='net.getCsrf'?{csrf:'CSRF_TOKEN_PROOF'}:q.method==='account.getUserInfo'?{error_code:500,error_msg:'Method not found.'}:null;
	  if(!reply)throw Error('unexpected method '+q.method);
	  setTimeout(()=>window.biliInject.biliCallbackReceived(cb,reply),1)}}};
	 const state={};Object.defineProperty(state,'textContent',{set(v){final=v;if(v.includes('BAIZ_CASE_COMPLETE')||v.includes('BAIZ_PROBE_ERROR'))completed()}});
	 vm.runInNewContext(js,{window,document:{getElementById:()=>state},fetch:(u,args)=>fetch(new URL(u,process.argv[1]),args),setTimeout,clearTimeout});
	 let timer;await Promise.race([done,new Promise((_,reject)=>{timer=setTimeout(()=>reject(Error('probe completion timeout')),3000)})]);clearTimeout(timer);
	 if(!final.includes('BAIZ_CASE_COMPLETE')||called!==1)throw Error(final||'call not dispatched');
	})().catch(e=>{console.error(e);process.exitCode=1})`
	for _, c := range p.Cases {
		if out, err := exec.Command(node, "-e", script, c.URL).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	var events []ProbeEvent
	if err = h.rt.store.transaction(func(tx *sql.Tx) error { var e error; events, e = list[ProbeEvent](tx, "probe_event"); return e }); err != nil {
		t.Fatal(err)
	}
	refs := []string{}
	statuses := map[string]string{}
	for _, e := range events {
		if e.ProbeID != p.ID || e.Kind != "jsapi_callback" {
			continue
		}
		refs = append(refs, e.ID)
		statuses[e.CaseID] = e.Status
		switch e.CaseID {
		case "csrf":
			if e.Status != "observed" || !strings.Contains(e.Data, "CSRF_TOKEN_PROOF") {
				t.Fatal("direct-method callback misclassified", e)
			}
		case "userinfo":
			if e.Status != "error_response" || !strings.Contains(e.Data, "error_code") {
				t.Fatal("error-object callback misclassified", e)
			}
		default:
			t.Fatal("unexpected case", e)
		}
	}
	if len(refs) != 2 || statuses["csrf"] != "observed" || statuses["userinfo"] != "error_response" {
		t.Fatal("callback contract not recorded", statuses, events)
	}
	current, _ := h.rt.store.Task(h.t.ID)
	if err = h.rt.store.transaction(func(tx *sql.Tx) error { return checkAttemptProbeRefs(tx, current, attempt, refs, "reproduced") }); err != nil {
		t.Fatal("observed direct-method callback did not count as proof", err)
	}
}

func TestProbeArgsReachUniversalDispatchPayload(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	h := newHostFixture(t)
	a := ValidationAttempt{ID: "attempt-args", RunID: h.run.ID, Status: "running", StartedAt: now()}
	mutateTask(t, h.rt.store, h.t.ID, func(task *Task) { task.ValidationAttempts = []ValidationAttempt{a} })
	in := probeStartInput{RequestID: "sink-args", AttemptID: a.ID, Bridges: []string{"biliInject"}, Cases: []ProbeCase{{ID: "sink", Path: "/page/www.bilibili.com/ak", Call: &ProbeCall{Bridge: "biliInject", Method: "net.uploadImage", Mode: "bili_universal", Args: `{"url":"/ak","base64Data":"AAAA"}`, DelayMs: 5}}}}
	p, err := h.rt.startProbe(h.sess, in)
	if err != nil {
		t.Fatal(err)
	}
	script := `const vm=require('node:vm');(async()=>{
 const page=await(await fetch(process.argv[1])).text(),js=page.match(/<script>([\s\S]*)<\/script>/)[1];
 let forwarded=0,called=0,final='',finish,seenPayload=null;
 const done=new Promise(r=>finish=r),old=()=>forwarded++;
 const window={biliInject:{biliCallbackReceived:old,postMessage(raw){called++;seenPayload=raw;const q=JSON.parse(raw);if(q.method!=='net.uploadImage')throw Error('wrong method');if(q.data.url!=='/ak'||q.data.base64Data!=='AAAA'||typeof q.data.callbackId!=='string')throw Error('args not merged: '+raw);this.biliCallbackReceived(q.data.callbackId,{code:0})}}};
 const state={};Object.defineProperty(state,'textContent',{set(v){final=v;if(v.includes('BAIZ_CASE_COMPLETE')||v.includes('BAIZ_PROBE_ERROR'))finish()}});
 vm.runInNewContext(js,{window,document:{getElementById:()=>state},fetch:(u,args)=>fetch(new URL(u,process.argv[1]),args),setTimeout,clearTimeout});
 let completionTimer;await Promise.race([done,new Promise((_,reject)=>{completionTimer=setTimeout(()=>reject(Error('probe completion timeout')),2000)})]);clearTimeout(completionTimer);if(!final.includes('BAIZ_CASE_COMPLETE')||called!==1)throw Error(final);
 })().catch(e=>{console.error(e);process.exitCode=1})`
	if out, err := exec.Command(node, "-e", script, p.Cases[0].URL).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	var events []ProbeEvent
	if err = h.rt.store.transaction(func(tx *sql.Tx) error { var e error; events, e = list[ProbeEvent](tx, "probe_event"); return e }); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, e := range events {
		if e.ProbeID == p.ID && e.Kind == "jsapi_callback" {
			count++
			if e.Status != "error_response" && e.Status != "observed" && e.Status != "unexpected_shape" {
				t.Fatal("object callback misclassified", e)
			}
			if !strings.Contains(e.Data, `"code":0`) {
				t.Fatal("callback payload missing", e)
			}
		}
	}
	if count != 1 {
		t.Fatal(events)
	}
}
