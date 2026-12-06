package submit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Page is the narrow browser surface a platform submitter may use. It is
// satisfied by the sidecar client in the CLI; tests use a fake.
type Page interface {
	Open(ctx context.Context, url string) error
	WaitLoad(ctx context.Context) error
	Eval(ctx context.Context, script string) ([]byte, error)
	Upload(ctx context.Context, selector string, files []string) error
	Screenshot(ctx context.Context, path string) error
	GetURL(ctx context.Context) (string, error)
}

// VulboxSubmitter fills the Vulbox vulnerability form from an approved report.
//
// It is rehearsal-only by default: it fills the form, verifies the values and
// takes a screenshot, but never clicks the final submit button. A real click
// requires Rehearsal=false AND AgreementApproved=true (the human approval
// attests the platform agreement), and the caller must already have passed the
// Action Gateway and consumed the single-use approval.
type VulboxSubmitter struct {
	Page              Page
	SubmitURL         string
	Rehearsal         bool
	AgreementApproved bool
	ScreenshotDir     string
	Now               func() time.Time
}

func (s *VulboxSubmitter) IsDryRun() bool { return s.Rehearsal }

func (s *VulboxSubmitter) Submit(ctx context.Context, req Request) (Result, error) {
	if s.Page == nil {
		return Result{}, fmt.Errorf("submit: vulbox browser page is nil")
	}
	if strings.TrimSpace(s.SubmitURL) == "" {
		return Result{}, fmt.Errorf("submit: vulbox submit URL is empty")
	}
	fields := req.Report.Fields
	for _, key := range []string{"title", "asset_url", "summary", "steps", "remediation", "severity"} {
		if strings.TrimSpace(fields[key]) == "" {
			return Result{}, fmt.Errorf("%w: approved report is missing %s", ErrNotSent, key)
		}
	}
	if err := s.Page.Open(ctx, s.SubmitURL); err != nil {
		return Result{}, fmt.Errorf("%w: open submit form: %v", ErrNotSent, err)
	}
	if err := s.Page.WaitLoad(ctx); err != nil {
		return Result{}, fmt.Errorf("%w: wait submit form: %v", ErrNotSent, err)
	}
	if err := s.fill(ctx, fields); err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrNotSent, err)
	}
	if len(req.Report.Attachments) > 0 {
		if err := s.Page.Upload(ctx, "input[type=file]", req.Report.Attachments); err != nil {
			return Result{}, fmt.Errorf("%w: upload attachments: %v", ErrNotSent, err)
		}
	}
	now := s.Now
	if now == nil {
		now = time.Now
	}
	shot := s.screenshot(ctx, req.Report.ID, now)
	if s.Rehearsal {
		return Result{Receipt: shot, Status: "REHEARSAL", DryRun: true}, nil
	}
	if !s.AgreementApproved {
		return Result{}, fmt.Errorf("%w: real Vulbox submission requires an explicit platform-agreement attestation", ErrNotSent)
	}
	if err := s.evalOK(ctx, agreementScript()); err != nil {
		return Result{}, fmt.Errorf("%w: accept platform agreement: %v", ErrNotSent, err)
	}
	if err := s.evalOK(ctx, submitClickScript()); err != nil {
		// The click may have reached the platform; this is AMBIGUOUS, never
		// ErrNotSent.
		return Result{}, fmt.Errorf("submit: click submit: %w", err)
	}
	if err := s.Page.WaitLoad(ctx); err != nil {
		return Result{}, fmt.Errorf("submit: wait submit result: %w", err)
	}
	body, _ := s.Page.Eval(ctx, `document.body.innerText.slice(0,1000)`)
	text := string(body)
	if !strings.Contains(text, "提交成功") && !strings.Contains(text, "已提交") {
		return Result{}, fmt.Errorf("submit: Vulbox success marker was not observed after submit")
	}
	url, _ := s.Page.GetURL(ctx)
	return Result{Receipt: url, Status: "SUBMITTED"}, nil
}

func (s *VulboxSubmitter) fill(ctx context.Context, fields map[string]string) error {
	severity := severityLabel(fields["severity"])
	scripts := []string{
		setValueScript("register_bug_title", fields["title"]),
		setValueScript("register_domain", fields["asset_url"]),
		setValueScript("register_bug_paper", fields["summary"]),
		setEditorScript(0, fields["steps"]),
		setEditorScript(1, fields["remediation"]),
		clickTextScript(severity),
	}
	for _, script := range scripts {
		if err := s.evalOK(ctx, script); err != nil {
			return fmt.Errorf("submit: fill Vulbox form: %w", err)
		}
	}
	// The vulnerability-type cascader is required; do not submit a form where
	// it could not be selected.
	if strings.TrimSpace(fields["vuln_type"]) != "" {
		if err := s.evalOK(ctx, selectCascaderScript(fields["vuln_type"])); err != nil {
			return fmt.Errorf("submit: select Vulbox vulnerability type: %w", err)
		}
	} else {
		return fmt.Errorf("submit: approved report is missing vuln_type")
	}
	return nil
}

func (s *VulboxSubmitter) screenshot(ctx context.Context, reportID string, now func() time.Time) string {
	dir := s.ScreenshotDir
	if dir == "" {
		return ""
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	path := filepath.Join(dir, "vulbox-"+safeName(reportID)+"-"+now().UTC().Format("20060102T150405")+".png")
	if err := s.Page.Screenshot(ctx, path); err != nil {
		return ""
	}
	return path
}

func (s *VulboxSubmitter) evalOK(ctx context.Context, script string) error {
	out, err := s.Page.Eval(ctx, script)
	if err != nil {
		return err
	}
	text := strings.TrimSpace(string(out))
	text = strings.Trim(text, `"`)
	if text != "ok" && text != "clicked" {
		return fmt.Errorf("page returned %q", text)
	}
	return nil
}

func severityLabel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "critical", "严重":
		return "严重"
	case "high", "高危":
		return "高危"
	case "medium", "中危":
		return "中危"
	case "low", "低危":
		return "低危"
	default:
		return strings.TrimSpace(raw)
	}
}

func setValueScript(id, value string) string {
	raw, _ := json.Marshal(value)
	return fmt.Sprintf(`(()=>{const e=document.getElementById(%q);if(!e)return 'missing:%s';const p=e.tagName==='TEXTAREA'?HTMLTextAreaElement.prototype:HTMLInputElement.prototype;const s=Object.getOwnPropertyDescriptor(p,'value').set;s.call(e,%s);e.dispatchEvent(new Event('input',{bubbles:true}));e.dispatchEvent(new Event('change',{bubbles:true}));return 'ok'})()`,
		id, id, string(raw))
}

func setEditorScript(index int, value string) string {
	raw, _ := json.Marshal(value)
	return fmt.Sprintf(`(()=>{const eds=[...document.querySelectorAll('.w-e-text')];if(eds.length<=%d)return 'missing-editor-%d';const e=eds[%d];e.innerText=%s;e.dispatchEvent(new InputEvent('input',{bubbles:true}));return 'ok'})()`,
		index, index, index, string(raw))
}

func clickTextScript(label string) string {
	raw, _ := json.Marshal(label)
	return fmt.Sprintf(`(()=>{const t=%s;const e=[...document.querySelectorAll('label,span,div')].find(x=>(x.textContent||'').trim()===t);if(!e)return 'missing-label:'+t;e.click();return 'ok'})()`, string(raw))
}

func selectCascaderScript(value string) string {
	raw, _ := json.Marshal(value)
	return fmt.Sprintf(`(()=>{const i=document.getElementById('register_bug_type');if(!i)return 'missing-cascader';i.click();const t=%s;const item=[...document.querySelectorAll('.ant-cascader-menu-item,.ant-select-dropdown li')].find(e=>(e.textContent||'').trim()===t);if(!item)return 'missing-cascader-option:'+t;item.click();return 'ok'})()`, string(raw))
}

func agreementScript() string {
	return `(()=>{const c=[...document.querySelectorAll('input[type=checkbox]')].find(e=>{const t=(e.closest('label')||e.parentElement||e).textContent||'';return t.includes('用户协议')||t.includes('同意')});if(!c)return 'missing-agreement';if(!c.checked)c.click();return 'ok'})()`
}

func submitClickScript() string {
	return `(()=>{const b=[...document.querySelectorAll('button')].find(e=>(e.textContent||'').replace(/\s/g,'')==='提交漏洞');if(!b)return 'missing-submit';b.click();return 'clicked'})()`
}

func safeName(s string) string {
	repl := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "?", "_", "&", "_", "=", "_")
	return repl.Replace(s)
}
