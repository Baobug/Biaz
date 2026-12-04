package platform

import (
	"database/sql"
	"os/exec"
	"strings"
	"testing"
)

func TestUniversalSuccessfulZeroCodeCallbackIsObserved(t *testing.T) {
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
	  const reply=q.method==='net.getCsrf'?{error_code:0,csrf:'CSRF_TOKEN_PROOF'}:q.method==='account.getUserInfo'?{error_code:500,error_msg:'Method not found.'}:null;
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

func TestGateMatrixUsesRuleStructureAndIndependentControls(t *testing.T) {
	for _, mode := range []string{"legacy", "anchored", "blocked-after-partial", "unrelated-domains", "one-case", "different-call", "valid"} {
		t.Run(mode, func(t *testing.T) {
			h, c, a, p := gateFixture(t)
			status := "not_reproduced"
			switch mode {
			case "legacy":
				c.Hypothesis.GateRule = nil
			case "anchored":
				c.Hypothesis.GateRule = &GateRule{Input: "host", Match: "anchored_regex"}
			case "blocked-after-partial":
				status = "blocked"
			case "unrelated-domains":
				p.Cases[1].Path = "/other.test/"
				p.Cases[2].Path = "/a.other.test/"
			case "one-case":
				p.Cases = p.Cases[:1]
				p.Cases[0].Path = "/www.bilibili.com/bilibili.com"
			case "different-call":
				p.Cases[2].Call = &ProbeCall{Bridge: "other", Method: "another"}
			}
			if err := h.rt.store.transaction(func(tx *sql.Tx) error { return save(tx, "probe_server", p.ID, p) }); err != nil {
				t.Fatal(err)
			}
			for _, pc := range p.Cases {
				completeProbeCase(t, h, a, p, pc.ID, "case_complete")
			}
			err := h.rt.store.transaction(func(tx *sql.Tx) error { return checkGateVariantMatrix(tx, h.t, c, a, status) })
			reject := mode == "unrelated-domains" || mode == "one-case" || mode == "different-call"
			if (err != nil) != reject {
				t.Fatal(mode, err)
			}
		})
	}
}

func TestGateMatrixUsesDeclaredBaseDomain(t *testing.T) {
	for _, domain := range []string{"example.co.uk", "example.do", "example.com"} {
		if !gatePathContainsDomain("/www."+domain+".html", domain, true) || !gatePathContainsDomain("/"+domain, domain, false) || gatePathContainsDomain("/www."+domain, domain, false) {
			t.Fatal("incorrect domain relationship", domain)
		}
	}
	if !gatePathContainsDomain("/www%2Eexample.com", "example.com", true) {
		t.Fatal("encoded path variant lost")
	}
	if validateGateRule(&GateRule{Input: "host_path", Match: "substring", BaseDomains: []string{""}}) == nil {
		t.Fatal("empty domain accepted")
	}
}
