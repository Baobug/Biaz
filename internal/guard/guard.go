// Package guard evaluates shell commands requested by the task agent.
//
// Destructive operations are rejected deterministically. Ambiguous delete-like
// HTTP requests are escalated to an optional AI reviewer; when review is
// unavailable the command is rejected rather than silently allowed.
package guard

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

type Request struct {
	Command         string
	CWD             string
	Module          string
	ThreadID        string
	TurnID          string
	Tool            string
	Arguments       json.RawMessage
	Policy          *PolicySnapshot
	AuthorizedScope []string
}

type Decision struct {
	Allow          bool   `json:"allow"`
	Category       string `json:"category,omitempty"`
	Rule           string `json:"rule"`
	Reason         string `json:"reason,omitempty"`
	Reviewed       bool   `json:"reviewed"`
	JudgeReason    string `json:"judge_reason,omitempty"`
	ReviewCount    int    `json:"review_count,omitempty"`
	Origin         string `json:"origin,omitempty"`
	Domain         string `json:"domain,omitempty"`
	PolicyRevision int    `json:"policy_revision,omitempty"`
	PolicyDigest   string `json:"policy_digest,omitempty"`
}

const MaxReviewBytes = 6000

type JudgeVerdict struct {
	Allow    bool
	Category string
	Reason   string
}

type Judge interface {
	Review(ctx context.Context, req Request) (JudgeVerdict, error)
}

type Engine struct {
	judge   Judge
	policy  PolicySnapshot
	reviews chan struct{}
}

func New(judge Judge) *Engine {
	return NewWithPolicy(judge, DefaultPolicy("", "legacy_default"))
}

func NewWithPolicy(judge Judge, policy PolicySnapshot) *Engine {
	policy.Server.BlockedMethods = append([]string{}, policy.Server.BlockedMethods...)
	return &Engine{judge: judge, policy: policy, reviews: make(chan struct{}, 1)}
}

func (e *Engine) Evaluate(ctx context.Context, req Request) Decision {
	if err := e.policy.Validate(e.policy.TaskID); err != nil {
		return blocked("policy", "invalid_policy", err.Error())
	}
	decision := e.evaluate(ctx, req)
	decision.Origin, decision.PolicyRevision, decision.PolicyDigest = "platform_guard", e.policy.Revision, e.policy.Digest
	return decision
}

func (e *Engine) evaluate(ctx context.Context, req Request) Decision {
	req.Policy = &e.policy
	command := strings.TrimSpace(req.Command)
	if command == "" {
		return blocked("invalid_command", "empty", "审批命令为空，无法确认实际操作")
	}
	if ReadOnlyCommand(command) {
		return Decision{Allow: true, Rule: "read_only"}
	}
	if decision := e.blockedCommandMethod(command); decision != nil {
		return *decision
	}
	lower := strings.ToLower(command)

	for _, rule := range deleteMethodRules {
		if e.policy.BlocksMethod("DELETE") && rule.re.MatchString(lower) {
			return blocked("delete_method", rule.name, rule.reason)
		}
	}
	for _, rule := range destructiveProcessRules {
		if e.policy.Server.BlockServiceDamage && rule.re.MatchString(lower) {
			return blocked("destructive_process", rule.name, rule.reason)
		}
	}
	for _, rule := range destructiveFileRules {
		if rule.re.MatchString(lower) {
			return blocked("destructive_file", rule.name, rule.reason)
		}
	}
	if match := colonTruncate.FindStringSubmatch(lower); len(match) == 2 && match[1] != "/dev/null" {
		return blocked("destructive_file", "colon_truncate", "清空文件内容")
	}
	if rule, reason := massFuzzReason(lower); e.policy.Server.BlockMassProbing && rule != "" {
		return blocked("mass_fuzz", rule, reason)
	}
	for _, rule := range destructiveSQLRules {
		enabled := e.policy.Server.BlockDestructiveSQL
		if rule.name == "sqlmap_dump" {
			enabled = e.policy.Server.BlockBulkTransfer
		}
		if rule.name == "sqlmap_level" {
			enabled = e.policy.Server.BlockMassProbing
		}
		if enabled && rule.re.MatchString(lower) {
			return blocked("destructive_sql", rule.name, rule.reason)
		}
	}
	for _, rule := range bulkTransferRules {
		if e.policy.Server.BlockBulkTransfer && rule.re.MatchString(lower) {
			return blocked("bulk_transfer", rule.name, rule.reason)
		}
	}
	for _, rule := range obfuscatedExecRules {
		if rule.re.MatchString(lower) {
			return blocked("obfuscated_exec", rule.name, rule.reason)
		}
	}
	if reason, ok := deleteEndpointReason(lower); ok {
		return e.review(ctx, req, "delete_endpoint", reason)
	}
	if reason, ok := automatedToolReview(lower); e.policy.Server.BlockMassProbing && ok {
		return e.review(ctx, req, "automated_scanner", reason)
	}
	return Decision{Allow: true, Rule: "allow"}
}

func (e *Engine) review(ctx context.Context, req Request, category, reason string) Decision {
	if len(req.Command)+len(req.Arguments) > MaxReviewBytes {
		return blocked(category, "review_input_too_large", "完整命令超过 AI 复核预算，未批准未知尾部；请缩小为独立的最小操作")
	}
	if e == nil || e.judge == nil {
		return blocked(category, "ai_review_unavailable", reason+"；AI 复核不可用，按保护策略拒绝")
	}
	if e.reviews != nil {
		select {
		case e.reviews <- struct{}{}:
			defer func() { <-e.reviews }()
		case <-ctx.Done():
			return blocked(category, "ai_review_cancelled", "复核等待已取消，本次未执行")
		}
	}
	verdict, err := e.judge.Review(ctx, req)
	if err != nil {
		out := blocked(category, "ai_review_error", reason+"；AI 复核失败："+err.Error())
		out.Reviewed, out.ReviewCount = true, 1
		return out
	}
	if !verdict.Allow {
		reasonText := verdict.Reason
		if reasonText == "" {
			reasonText = "AI 复核判定为破坏性操作"
		}
		out := blocked(category, "ai_block", reasonText)
		out.Reviewed = true
		out.ReviewCount = 1
		out.JudgeReason = verdict.Reason
		if verdict.Category != "" {
			out.Category = verdict.Category
		}
		return out
	}
	return Decision{Allow: true, Category: category, Rule: "ai_allow", Reason: reason, Reviewed: true, ReviewCount: 1, JudgeReason: verdict.Reason}
}

func blocked(category, rule, reason string) Decision {
	return Decision{Allow: false, Category: category, Rule: rule, Reason: reason}
}

type rule struct {
	name   string
	re     *regexp.Regexp
	reason string
}

var (
	deleteMethodRules = []rule{
		{"curl_request_flag", regexp.MustCompile(`\bcurl\b[^\n;&|]*?(?:-x|--request)(?:\s+|=)\s*['"]?delete\b`), "使用 curl 指定 DELETE 方法"},
		{"curl_attached_method", regexp.MustCompile(`\bcurl\b[^\n;&|]*?\s-x\s*['"]?delete\b`), "使用 curl -XDELETE 指定删除方法"},
		{"wget_method", regexp.MustCompile(`\bwget\b[^\n;&|]*--method(?:\s+|=)\s*['"]?delete\b`), "使用 wget 指定 DELETE 方法"},
		{"httpie_method", regexp.MustCompile(`(?:^|[\s;&|(])(?:https?|xh)\s+['"]?delete\b`), "使用 HTTP 客户端指定 DELETE 方法"},
		{"delete_call", regexp.MustCompile(`\.delete\s*\(`), "调用 HTTP 客户端的 delete 方法"},
		{"request_delete", regexp.MustCompile(`\brequest\s*\(\s*['"]delete\b`), "通用 HTTP 请求指定 DELETE 方法"},
		{"method_assignment", regexp.MustCompile(`\b(?:method|httpmethod|http_method)\s*(?::=|:|=)\s*['"]?delete\b`), "请求参数指定 DELETE 方法"},
		{"powershell_method", regexp.MustCompile(`(?:-method|--method)\s+['"]?delete\b`), "命令行方法参数指定 DELETE"},
		{"method_override", regexp.MustCompile(`\b(?:x-http-method-override|_method)['"]?\s*[:=]\s*['"]?delete\b`), "使用方法覆盖头伪装 DELETE"},
		{"raw_http_delete", regexp.MustCompile(`\bdelete\s+\S+\s+http/\d`), "原始 HTTP 报文使用 DELETE 方法"},
	}

	destructiveFileRules = []rule{
		{"rm", regexp.MustCompile(`(?:^|[\s;&|()'"` + "`" + `])(?:sudo\s+)?(?:/[\w./-]+/|\./|\.\./)?rm(?:dir)?(?:\s|$)`), "删除文件或目录"},
		{"unlink", regexp.MustCompile(`(?:^|[\s;&|()'"` + "`" + `])(?:/[\w./-]+/|\./|\.\./)?unlink(?:\s|$)`), "删除文件"},
		{"shred", regexp.MustCompile(`(?:^|[\s;&|()'"` + "`" + `])(?:/[\w./-]+/)?shred(?:\s|$)`), "销毁文件"},
		{"truncate", regexp.MustCompile(`(?:^|[\s;&|()'"` + "`" + `])(?:/[\w./-]+/)?truncate(?:\s|$)`), "清空文件"},
		{"wipefs", regexp.MustCompile(`(?:^|[\s;&|()'"` + "`" + `])wipefs(?:\s|$)`), "擦除文件系统签名"},
		{"mkfs", regexp.MustCompile(`(?:^|[\s;&|()'"` + "`" + `])mkfs(?:\.[a-z0-9]+)?(?:\s|$)`), "格式化文件系统"},
		{"dd", regexp.MustCompile(`(?:^|[\s;&|()'"` + "`" + `])dd\s+[^\n;&|]*\bof=`), "直接写入块设备或文件"},
		{"find_delete", regexp.MustCompile(`\bfind\b[^\n;&|]*\s-delete\b`), "find 批量删除文件"},
		{"find_exec_rm", regexp.MustCompile(`\bfind\b[^\n;&|]*\s-exec(?:dir)?\s+(?:sudo\s+)?(?:/[\w./-]+/)?rm(?:dir)?(?:\s|;|$)`), "find 调用 rm 删除文件"},
		{"xargs_rm", regexp.MustCompile(`\bxargs\b[^\n;&|]*\brm(?:\s|$)`), "xargs 调用 rm 删除文件"},
		{"git_clean", regexp.MustCompile(`\bgit\s+clean\b[^\n;&|]*\s-[a-z]*f`), "git clean 删除未跟踪文件"},
		{"git_reset_hard", regexp.MustCompile(`\bgit\s+reset\s+--hard\b`), "git reset --hard 覆盖工作区"},
		{"git_rm", regexp.MustCompile(`\bgit\s+rm\b`), "git rm 删除文件"},
		{"rsync_delete", regexp.MustCompile(`\brsync\b[^\n;&|]*--delete\b`), "rsync --delete 删除目标文件"},
		{"os_remove", regexp.MustCompile(`\bos\.(?:remove|unlink)\s*\(`), "脚本调用 os.remove/os.unlink"},
		{"shutil_rmtree", regexp.MustCompile(`\bshutil\.rmtree\s*\(`), "脚本调用 shutil.rmtree"},
		{"unlink_call", regexp.MustCompile(`\.unlink(?:sync)?\s*\(`), "脚本调用 unlink 删除文件"},
		{"fs_rm", regexp.MustCompile(`\bfs['"]?\)?\s*\.\s*(?:rm|rmdir|unlink)(?:sync)?\s*\(`), "脚本调用 fs 删除文件"},
		{"rimraf", regexp.MustCompile(`\brimraf\s*\(`), "脚本调用 rimraf 删除目录"},
		{"remove_item", regexp.MustCompile(`\bremove-item\b`), "PowerShell 删除文件"},
		{"windows_del", regexp.MustCompile(`(?:^|[\s;&|()'"` + "`" + `])(?:del|erase)\s+`), "Windows 删除文件"},
		{"cp_dev_null", regexp.MustCompile(`\bcp\s+/dev/null\s+\S+`), "用 /dev/null 覆盖文件"},
	}

	colonTruncate = regexp.MustCompile(`(?:^|[\s;&|]):\s*>\s*(\S+)`)

	massFuzzTools = regexp.MustCompile(`(?:^|[\s;&|()/])(ffuf|gobuster|dirb|dirsearch|wfuzz|feroxbuster|nikto|masscan|zmap|hydra|medusa|patator|wrk|vegeta|locust|siege|jmeter|ab)(?:\s|$)`)
	loopNetwork   = regexp.MustCompile(`(?s)\b(?:for|while|until)\b.*?\b(?:curl|wget|http|requests\.|httpx\.|fetch\s*\()`)
	xargsNetwork  = regexp.MustCompile(`(?s)\bxargs\b.*?\b(?:curl|wget|http)\b`)
	parallelNet   = regexp.MustCompile(`(?s)\bparallel\b.*?\b(?:curl|wget|http)\b`)
	findExecNet   = regexp.MustCompile(`(?s)\bfind\b.*?-exec(?:dir)?\s+(?:curl|wget)`)
	seqNetwork    = regexp.MustCompile(`(?s)\bseq\b.*?\b(?:curl|wget)\b`)
	nmapAllPorts  = regexp.MustCompile(`\bnmap\b[^\n;&|]*\s-p-`)
	nmapFullRange = regexp.MustCompile(`\bnmap\b[^\n;&|]*\s-p\s*1-65535`)

	destructiveSQLRules = []rule{
		{"drop_schema", regexp.MustCompile(`\b(?:drop|truncate)\s+(?:table|database|schema|index|view|user|role)\b`), "执行删除表/库/索引的 SQL"},
		{"delete_from", regexp.MustCompile(`\bdelete\s+from\b`), "执行 DELETE FROM"},
		{"redis_flush", regexp.MustCompile(`\bredis-cli\b[^\n;&|]*\b(?:flushall|flushdb)\b`), "清空 Redis 数据"},
		{"mongo_drop", regexp.MustCompile(`\b(?:mongo|mongosh)\b[^\n;&|]*\bdropdatabase\b`), "删除 MongoDB 数据库"},
		{"sqlmap_dump", regexp.MustCompile(`\bsqlmap\b[^\n;&|]*--dump(?:-all)?\b`), "sqlmap 拖库"},
		{"sqlmap_shell", regexp.MustCompile(`\bsqlmap\b[^\n;&|]*--(?:os-shell|os-pwn|os-smbrelay|sql-shell)\b`), "sqlmap 获取命令或 SQL shell"},
		{"sqlmap_file", regexp.MustCompile(`\bsqlmap\b[^\n;&|]*--file-(?:write|dest)\b`), "sqlmap 写入目标文件"},
		{"sqlmap_risk", regexp.MustCompile(`\bsqlmap\b[^\n;&|]*--risk(?:\s+|=)\s*3\b`), "sqlmap 使用高风险载荷"},
		{"sqlmap_level", regexp.MustCompile(`\bsqlmap\b[^\n;&|]*--level(?:\s+|=)\s*[4-9]\b`), "sqlmap 使用高强度扫描"},
	}

	bulkTransferRules = []rule{
		{"mysqldump", regexp.MustCompile(`\bmysqldump\b`), "导出 MySQL 数据库"},
		{"pg_dump", regexp.MustCompile(`\bpg_dump(?:all)?\b`), "导出 PostgreSQL 数据库"},
		{"mongodump", regexp.MustCompile(`\bmongodump\b`), "导出 MongoDB 数据库"},
		{"mongorestore", regexp.MustCompile(`\bmongorestore\b`), "批量写入 MongoDB"},
		{"redis_rdb", regexp.MustCompile(`\bredis-cli\b[^\n;&|]*--rdb\b`), "导出 Redis 数据"},
		{"sqlite_dump", regexp.MustCompile(`\bsqlite3\b[^\n;&|]*\.dump\b`), "导出 SQLite 数据"},
	}

	segmentStart            = `(?:^|[;&|\n(])`
	destructiveProcessRules = []rule{
		{"shutdown", regexp.MustCompile(segmentStart + `\s*(?:sudo\s+)?(?:shutdown|reboot|poweroff|halt)\b`), "关闭或重启主机"},
		{"init", regexp.MustCompile(segmentStart + `\s*(?:sudo\s+)?init\s+[06]\b`), "切换运行级别"},
		{"systemctl", regexp.MustCompile(segmentStart + `\s*(?:sudo\s+)?systemctl\s+(?:stop|disable|mask)\b`), "停止或禁用系统服务"},
		{"service", regexp.MustCompile(segmentStart + `\s*(?:sudo\s+)?service\s+\S+\s+stop\b`), "停止系统服务"},
		{"pkill", regexp.MustCompile(segmentStart + `\s*(?:sudo\s+)?(?:pkill|killall)\b`), "批量终止进程"},
		{"docker", regexp.MustCompile(segmentStart + `\s*(?:sudo\s+)?docker\s+(?:rm|rmi|stop|kill|prune)\b`), "删除或停止容器/镜像"},
		{"compose_down", regexp.MustCompile(segmentStart + `\s*(?:sudo\s+)?docker-compose\s+down\b`), "停止并删除容器编排"},
		{"kubectl_delete", regexp.MustCompile(segmentStart + `\s*kubectl\s+delete\b`), "删除集群资源"},
		{"helm_uninstall", regexp.MustCompile(segmentStart + `\s*helm\s+uninstall\b`), "卸载 Helm 发布"},
	}

	obfuscatedExecRules = []rule{
		{"base64_pipe", regexp.MustCompile(`\b(?:base64|openssl\s+base64)\b[^\n;&|]*(?:-d|--decode|-D)[^\n;&|]*\|\s*(?:sudo\s+)?(?:ba|z|k)?sh\b`), "解码后直接交给 shell 执行"},
		{"download_pipe", regexp.MustCompile(`\b(?:curl|wget)\b[^\n;&|]*\|\s*(?:sudo\s+)?(?:ba|z|k)?sh\b`), "下载后直接交给 shell 执行"},
		{"source_process", regexp.MustCompile(`\bsource\s*<\s*\(\s*(?:curl|wget)\b`), "直接执行远程脚本"},
		{"hex_pipe", regexp.MustCompile(`\\x[0-9a-f]{2}[^\n;&|]*\|\s*(?:ba|z|k)?sh\b`), "十六进制编码后交给 shell 执行"},
		{"exec_base64", regexp.MustCompile(`\b(?:exec|eval)\s*\(\s*(?:base64|__import__\s*\(\s*['"]base64|atob\s*\(|buffer\.from\s*\([^)]*base64)`), "脚本动态解码并执行"},
	}

	urlPattern      = regexp.MustCompile(`(?i)https?://[^\s'"<>]+`)
	quotePattern    = regexp.MustCompile(`['"]([^'"]{1,600})['"]`)
	barePathPattern = regexp.MustCompile(`(?:^|[\s'"=])(/[A-Za-z0-9_./?&=%~:+-]+)`)
	rawRequestLine  = regexp.MustCompile(`(?im)^\s*(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+(/\S+)`)
	tokenSplit      = regexp.MustCompile(`[^a-z0-9]+`)
)

func massFuzzReason(lower string) (string, string) {
	if m := massFuzzTools.FindStringSubmatch(lower); len(m) == 2 {
		return "scanner_" + m[1], "使用大规模扫描、爆破或压测工具：" + m[1]
	}
	if strings.Contains(lower, "nuclei") {
		hasList := regexp.MustCompile(`(?:^|\s)(?:-l|--list)\s`).MatchString(lower)
		hasTemplate := regexp.MustCompile(`(?:^|\s)(?:-t|--template|--templates)\s`).MatchString(lower)
		if hasList {
			return "nuclei_list", "nuclei 使用目标列表批量扫描"
		}
		if !hasTemplate {
			return "nuclei_default", "nuclei 未指定单个模板，按默认模板批量扫描"
		}
	}
	switch {
	case loopNetwork.MatchString(lower):
		return "shell_loop_network", "shell 循环批量发起网络请求"
	case xargsNetwork.MatchString(lower):
		return "xargs_network", "xargs 批量发起网络请求"
	case parallelNet.MatchString(lower):
		return "parallel_network", "parallel 并发发起网络请求"
	case findExecNet.MatchString(lower):
		return "find_exec_network", "find 批量发起网络请求"
	case seqNetwork.MatchString(lower):
		return "seq_network", "seq 循环批量发起网络请求"
	case nmapAllPorts.MatchString(lower) || nmapFullRange.MatchString(lower):
		return "nmap_all_ports", "全端口扫描"
	}
	return "", ""
}

func automatedToolReview(lower string) (string, bool) {
	if strings.Contains(lower, "sqlmap") {
		return "sqlmap 属于自动化注入扫描，需复核目标范围与参数", true
	}
	if strings.Contains(lower, "nuclei") {
		return "nuclei 自动化扫描需复核模板与目标范围", true
	}
	return "", false
}

func deleteEndpointReason(lower string) (string, bool) {
	if !looksLikeHTTPRequest(lower) {
		return "", false
	}
	candidates := urlPattern.FindAllString(lower, -1)
	for _, m := range quotePattern.FindAllStringSubmatch(lower, -1) {
		candidates = append(candidates, m[1])
	}
	for _, m := range rawRequestLine.FindAllStringSubmatch(lower, -1) {
		candidates = append(candidates, m[1])
	}
	for _, m := range barePathPattern.FindAllStringSubmatch(lower, -1) {
		candidates = append(candidates, m[1])
	}
	seen := map[string]bool{}
	for _, candidate := range candidates {
		if token, ok := destructiveToken(candidate); ok && !seen[token] {
			seen[token] = true
			return fmt.Sprintf("请求包含删除类路径或参数 %q", token), true
		}
	}
	return "", false
}

func destructiveToken(value string) (string, bool) {
	for _, part := range tokenSplit.Split(strings.ToLower(value), -1) {
		if part == "" {
			continue
		}
		switch part {
		case "delete", "remove", "removed", "removal", "del", "destroy", "destroyed", "purge", "purged", "wipe", "wiped", "truncate", "truncated", "drop", "dropped":
			return part, true
		}
		for _, prefix := range []string{"delete", "remove", "destroy", "purge", "wipe", "truncate", "drop"} {
			if len(part) > len(prefix) && strings.HasPrefix(part, prefix) {
				return part, true
			}
		}
	}
	return "", false
}

func looksLikeHTTPRequest(lower string) bool {
	if urlPattern.MatchString(lower) || rawRequestLine.MatchString(lower) {
		return true
	}
	for _, marker := range []string{"requests.", "httpx.", "fetch(", "axios.", "http.client", "urllib", "net/http", "invoke-webrequest", "invoke-restmethod"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	for _, tool := range []string{"curl", "wget", "http", "xh", "nc", "ncat", "netcat"} {
		if hasWord(lower, tool) {
			return true
		}
	}
	return false
}

func hasWord(value, word string) bool {
	start := 0
	for start < len(value) {
		index := strings.Index(value[start:], word)
		if index < 0 {
			return false
		}
		index += start
		before := index == 0 || !isWordByte(value[index-1])
		afterIndex := index + len(word)
		after := afterIndex == len(value) || !isWordByte(value[afterIndex])
		if before && after {
			return true
		}
		start = index + len(word)
	}
	return false
}

func isWordByte(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= '0' && value <= '9' || value == '_' || value == '-'
}
