package platform

import (
	"encoding/json"
	"html/template"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Method names are data inside a JSON postMessage payload, never code: a safe
// identifier token keeps shell/JS metacharacters out while allowing any real
// bridge method the validation needs.
var probeMethodRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.]{0,79}$`)

// No executable script is accepted from a caller. Callback values are echoed
// back verbatim (bounded, truncated) so the host can inspect real contracts.
type ProbeCall struct {
	Bridge        string `json:"bridge"`
	Method        string `json:"method"`
	Mode          string `json:"mode"` // callback, json, or the controlled bili_universal dispatcher
	CallbackField string `json:"callback_field,omitempty"`
	MatchField    string `json:"match_field,omitempty"`
	MatchValue    string `json:"match_value,omitempty"`
	// Args is a JSON object merged into the dispatch payload (e.g. the url and
	// base64Data that net.uploadImage requires). It is data, never code: the
	// template merges it client-side under the host-injected callbackId.
	Args    string `json:"args,omitempty"`
	DelayMs int    `json:"delay_ms,omitempty"`
}

type ProbeCase struct {
	Required bool       `json:"required,omitempty"` // Necessary control for a positive result.
	ID       string     `json:"id"`
	Path     string     `json:"path"`
	URL      string     `json:"url,omitempty"`
	Call     *ProbeCall `json:"call,omitempty"`
	// HTML replaces the fixed template page for this case: the model authors
	// the page (like an attacker-controlled one), the host serves it verbatim
	// and records every request the page makes as server-observed evidence.
	HTML string `json:"html,omitempty"`
}

func normalizeProbeCases(in *probeStartInput) error {
	if len(in.Cases) > 64 {
		return bad("探针最多64个独立用例")
	}
	seen := map[string]bool{}
	for i := range in.Cases {
		c := &in.Cases[i]
		if !safeStorageID(c.ID) || len(c.ID) > 80 || seen[c.ID] || c.URL != "" {
			return bad("用例ID无效、重复或包含外部URL")
		}
		seen[c.ID] = true
		if c.Path == "" {
			c.Path = "/page"
		}
		u, err := url.Parse(c.Path)
		if err != nil || u.IsAbs() || u.Host != "" || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(c.Path, "/") || strings.HasPrefix(c.Path, "//") || path.Clean(u.Path) != u.Path || strings.ContainsAny(u.Path, "\\\x00") || len(c.Path) > 512 {
			return bad("用例path须为无查询参数的规范绝对路径")
		}
		if len(c.HTML) > 65536 {
			return bad("自定义页面源码超过64KiB")
		}
		if c.HTML != "" && !utf8.ValidString(c.HTML) {
			return bad("自定义页面须为合法UTF-8文本")
		}
		if c.Required && c.Call == nil {
			return bad("required对照须声明call，以核对实际调用与完成；自定义页面用proof独立证明")
		}
		if c.Call == nil {
			continue
		}
		if in.AttemptID == "" {
			return bad("实际JSAPI调用必须绑定attempt_id")
		}
		call := c.Call
		if !slices.Contains(in.Bridges, call.Bridge) {
			return bad("调用桥须在bridges中声明")
		}
		if !probeMethodRe.MatchString(call.Method) {
			return bad("方法名须为桥上的安全标识符：字母开头，仅字母/数字/点/下划线")
		}
		if call.Mode == "" {
			call.Mode = "json"
		}
		if call.Mode != "callback" && call.Mode != "json" && call.Mode != "bili_universal" {
			return bad("JSAPI模式须为callback、json或bili_universal")
		}
		if call.CallbackField == "" {
			call.CallbackField = "callback"
		}
		if !probeBridgeName.MatchString(call.CallbackField) || call.MatchField != "" && !probeBridgeName.MatchString(call.MatchField) || len(call.MatchValue) > 80 {
			return bad("回调判据无效")
		}
		if len(call.Args) > 20000 {
			return bad("调用参数超过20000字符")
		}
		if call.Args != "" {
			var parsed any
			if err := json.Unmarshal([]byte(call.Args), &parsed); err != nil {
				return bad("调用参数须为合法JSON")
			}
			if _, ok := parsed.(map[string]any); !ok {
				return bad("调用参数须为JSON对象")
			}
		}
		if call.DelayMs < 0 || call.DelayMs > 10000 {
			return bad("调用延时须在0-10000毫秒之间")
		}
	}
	return nil
}

var probePage = template.Must(template.New("probe").Parse(`<!doctype html><meta charset="utf-8"><title>Baiz controlled probe</title><pre id="state">loading</pre><script>
const marker={{.Marker}}, nonce={{.Nonce}}, endpoint={{.Beacon}}, bridges={{.Bridges}}, caseID={{.CaseID}}, testCase={{.Case}};
const clip=v=>{try{const s=typeof v==='string'?v:JSON.stringify(v);return typeof s==='string'&&s.length>20000?s.slice(0,20000):String(s??'')}catch{return ''}};
async function send(kind,bridge,status,data){const body={nonce,marker,case_id:caseID,kind,bridge,status};if(data!==undefined&&data!=='')body.data=clip(data);const r=await fetch(endpoint,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)});if(!r.ok)throw new Error('beacon rejected '+r.status)}
const delay=ms=>new Promise(resolve=>setTimeout(resolve,ms));
async function callReadOnly(call){
 const b=window[call.bridge], universal=call.mode==='bili_universal', method=universal?'postMessage':call.method;
 if(!b||typeof b[method]!=='function'){await send('jsapi_result',call.bridge,'method_absent');return}
 let extra={};try{const parsed=call.args?JSON.parse(call.args):null;if(parsed&&typeof parsed==='object'&&!Array.isArray(parsed))extra=parsed}catch{}
 await delay(Math.min(Math.max(call.delay_ms||0,0),10000));
 const name='__baiz_'+nonce;
 let finished=false,resolve,restore=()=>{};
 const result=new Promise(r=>resolve=r);
 function callback(value){
  if(finished)return;finished=true;
  let data=value,status='observed';
  try{if(typeof data==='string')data=JSON.parse(data)}catch{}
  if(universal){const object=data&&typeof data==='object'&&!Array.isArray(data),failure=object&&(['code','error_code'].some(k=>Object.prototype.hasOwnProperty.call(data,k)&&data[k]!==0&&data[k]!=='0'&&data[k]!==null));status=Array.isArray(data)?'support_list':failure?'error_response':object?'observed':'unexpected_shape'}
  if(call.match_field){try{status=data&&Object.prototype.hasOwnProperty.call(data,call.match_field)&&String(data[call.match_field])===call.match_value?'matched':'unmatched'}catch{status='unmatched'}}
  resolve(send('jsapi_callback',call.bridge,status,value));
 }
 if(universal){
  const key='biliCallbackReceived', previous=b[key], own=Object.prototype.hasOwnProperty.call(b,key);
  const receiver=function(id,...values){if(String(id)===name){callback(values.length>1&&typeof values[0]==='string'?values[1]:values[0]);return}if(typeof previous==='function')return previous.apply(this,[id,...values])};
  try{b[key]=receiver;if(b[key]!==receiver)throw new Error('readonly callback property')}
  catch{await send('jsapi_result',call.bridge,'callback_unavailable');return}
  restore=()=>{try{if(b[key]===receiver){if(own)b[key]=previous;else delete b[key]}}catch{}};
 }else{window[name]=callback;restore=()=>{delete window[name]}};
 let timer;
 try{
  await send('jsapi_call',call.bridge,'started');
  try{
   if(universal)b.postMessage(JSON.stringify({method:call.method,data:Object.assign({},extra,{callbackId:name})}));
   else if(call.mode==='callback')b[method](callback);
   else{const args=Object.assign({},extra);args[call.callback_field]=name;b[method](JSON.stringify(args))}
  }catch(e){if(!finished){finished=true;resolve(send('jsapi_result',call.bridge,'call_error',String(e&&e.message||e)))}}
  timer=setTimeout(()=>{if(!finished){finished=true;resolve(send('jsapi_result',call.bridge,'callback_timeout'))}},20000);
  await result;
 }finally{clearTimeout(timer);restore()}
}

(async()=>{
 await send('canary_echo','','received');document.getElementById('state').textContent='BAIZ_BASELINE_BEACON_ACCEPTED '+marker+' BRIDGE_INVENTORY_PENDING';
 const pending=new Set(bridges);
 for(let attempt=0;attempt<200&&pending.size;attempt++){for(const bridge of pending){let present=false;try{present=typeof window[bridge]!=='undefined'}catch{}if(present){await send('bridge_inventory',bridge,'present');pending.delete(bridge)}}if(pending.size)await delay(100)}
 for(const bridge of pending)await send('bridge_inventory',bridge,'absent');
 if(testCase&&testCase.call)await callReadOnly(testCase.call);
 await send('case_complete','','finished');
 document.getElementById('state').textContent='BAIZ_BASELINE_BEACON_ACCEPTED '+marker+' BRIDGE_INVENTORY_FINAL BAIZ_CASE_COMPLETE '+caseID;
})().catch(e=>document.getElementById('state').textContent='BAIZ_PROBE_ERROR '+e.message);
</script>`))
