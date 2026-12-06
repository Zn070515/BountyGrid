package submit

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Zn070515/BountyGrid/internal/domain"
)

type fakePage struct {
	opened      bool
	scripts     []string
	uploads     [][]string
	screenshots []string
	url         string
}

func (p *fakePage) Open(context.Context, string) error {
	p.opened = true
	return nil
}
func (p *fakePage) WaitLoad(context.Context) error { return nil }
func (p *fakePage) Eval(_ context.Context, script string) ([]byte, error) {
	p.scripts = append(p.scripts, script)
	switch {
	case strings.Contains(script, "document.body.innerText"):
		return []byte("提交成功"), nil
	case strings.Contains(script, "b.click()"):
		return []byte("clicked"), nil
	default:
		return []byte("ok"), nil
	}
}
func (p *fakePage) Upload(_ context.Context, _ string, files []string) error {
	p.uploads = append(p.uploads, append([]string(nil), files...))
	return nil
}
func (p *fakePage) Screenshot(_ context.Context, path string) error {
	p.screenshots = append(p.screenshots, path)
	return nil
}
func (p *fakePage) GetURL(context.Context) (string, error) { return p.url, nil }

func vulboxRequest() Request {
	return Request{
		Report: domain.ReportDraft{
			ID: "report-1",
			Fields: map[string]string{
				"title": "JLC 某系统 XSS", "asset_url": "https://www.jlc.com/x",
				"vuln_type": "XSS", "severity": "high", "summary": "summary",
				"steps": "steps", "remediation": "remediation",
			},
			Attachments: []string{"proof.png"},
		},
	}
}

func TestVulboxSubmitterRehearsalFillsWithoutSubmitting(t *testing.T) {
	page := &fakePage{url: "https://user.vulbox.com/management/submit/3277"}
	s := &VulboxSubmitter{
		Page: page, SubmitURL: "https://user.vulbox.com/management/submit/3277",
		Rehearsal: true, ScreenshotDir: t.TempDir(),
	}
	result, err := s.Submit(context.Background(), vulboxRequest())
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "REHEARSAL" || !result.DryRun {
		t.Fatalf("result = %+v", result)
	}
	if len(page.uploads) != 1 || len(page.uploads[0]) != 1 {
		t.Fatalf("uploads = %+v", page.uploads)
	}
	if len(page.screenshots) != 1 {
		t.Fatalf("screenshots = %v", page.screenshots)
	}
	for _, script := range page.scripts {
		if strings.Contains(script, "b.click()") {
			t.Fatal("rehearsal clicked the final submit button")
		}
	}
}

func TestVulboxSubmitterRealRequiresAgreement(t *testing.T) {
	page := &fakePage{}
	s := &VulboxSubmitter{
		Page: page, SubmitURL: "https://user.vulbox.com/management/submit/3277",
	}
	if _, err := s.Submit(context.Background(), vulboxRequest()); err == nil {
		t.Fatal("real submission without agreement attestation was accepted")
	}
	for _, script := range page.scripts {
		if strings.Contains(script, "b.click()") {
			t.Fatal("submitted without agreement")
		}
	}
}

func TestVulboxSubmitterRealClicksOnlyAfterAgreement(t *testing.T) {
	page := &fakePage{url: "https://user.vulbox.com/management/submit/success"}
	s := &VulboxSubmitter{
		Page: page, SubmitURL: "https://user.vulbox.com/management/submit/3277",
		AgreementApproved: true,
	}
	result, err := s.Submit(context.Background(), vulboxRequest())
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "SUBMITTED" || result.Receipt == "" {
		t.Fatalf("result = %+v", result)
	}
	agreed := false
	for _, script := range page.scripts {
		if strings.Contains(script, "input[type=checkbox]") {
			agreed = true
		}
	}
	if !agreed {
		t.Fatal("agreement checkbox was not handled")
	}
}

func TestVulboxSubmitterRejectsIncompleteReport(t *testing.T) {
	page := &fakePage{}
	s := &VulboxSubmitter{Page: page, SubmitURL: "https://user.vulbox.com/management/submit/3277"}
	req := vulboxRequest()
	req.Report.Fields["steps"] = ""
	if _, err := s.Submit(context.Background(), req); err == nil {
		t.Fatal("incomplete report accepted")
	}
	if page.opened {
		t.Fatal("browser opened for an incomplete report")
	}
}

func TestVulboxSubmitterRejectsMissingVulnType(t *testing.T) {
	page := &fakePage{}
	s := &VulboxSubmitter{Page: page, SubmitURL: "https://user.vulbox.com/management/submit/3277", Rehearsal: true}
	req := vulboxRequest()
	req.Report.Fields["vuln_type"] = ""
	if _, err := s.Submit(context.Background(), req); err == nil {
		t.Fatal("missing vuln type accepted")
	}
}

func TestVulboxSubmitterPreSubmitFailureIsNotSent(t *testing.T) {
	page := &missingFieldPage{}
	s := &VulboxSubmitter{
		Page: page, SubmitURL: "https://user.vulbox.com/management/submit/3277",
		Rehearsal: true,
	}
	_, err := s.Submit(context.Background(), vulboxRequest())
	if !errors.Is(err, ErrNotSent) {
		t.Fatalf("err = %v, want ErrNotSent", err)
	}
}

type missingFieldPage struct{ fakePage }

func (p *missingFieldPage) Eval(context.Context, string) ([]byte, error) {
	return []byte("missing:register_bug_title"), nil
}
