package app

import (
	"context"
	"testing"
)

// 空间占用 lists the mailbox; opening it shows its breakdown, and 分析全部邮件
// runs the analysis until all the mail is counted.
func TestSettingsStorage(t *testing.T) {
	h, acc := withAccount(t)
	h.syncNow(acc)
	h.openSettings("storage")
	h.see("邮箱")
	h.see("已下载的附件")
	h.click("alice@example.com · 空间占用")
	h.see("邮箱用量")
	h.see("只统计了同步到这台电脑的邮件")
	h.click("分析全部邮件")
	h.until("the analysis done", func() bool {
		r, err := h.env.Svc.StorageUsage(context.Background(), acc.ID)
		return err == nil && !r.Analysis.Done.IsZero()
	})
	h.until("the page shows it done", func() bool {
		h.advance(storagePollEvery) // the page reads the progress again
		_, ok := h.tt.Find("已统计全部邮件")
		return ok
	})
}
