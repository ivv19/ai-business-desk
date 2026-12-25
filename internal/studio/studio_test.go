package studio

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestApprovalAndMeasurement(t *testing.T) {
	now := time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC)
	d := generate(Brief{
		Title:           "客户来咨询时你正在剪片",
		Channel:         "douyin",
		Scene:           "忙时错过报价",
		Topic:           "接待整理",
		Audience:        "独立剪辑师",
		CustomerProfile: "有长期企业客户的剪辑师",
		Proof:           "合成流程示例",
		CTA:             "提交脱敏需求",
	}, now)
	if len(d.Shots) != 4 || !strings.Contains(d.Hypothesis, "假设") || !strings.Contains(d.Copy, "提交脱敏需求") {
		t.Fatalf("content brief lost facts: %+v", d)
	}
	pub := action{Action: "publish", Link: "https://example.test/draft"}
	if err := apply(&d, pub, now); err == nil {
		t.Fatal("unapproved draft published")
	}
	if err := apply(&d, action{Action: "approve", Copy: "审核后的文案"}, now); err != nil {
		t.Fatal(err)
	}
	if err := apply(&d, action{Action: "publish", Link: "javascript:alert(1)"}, now); err == nil {
		t.Fatal("unsupported link accepted")
	}
	if err := apply(&d, pub, now); err != nil {
		t.Fatal(err)
	}
	if err := apply(&d, action{Action: "measure", Views: 10, Inquiries: 5, Qualified: 6}, now); err == nil {
		t.Fatal("invalid funnel accepted")
	}
	if err := apply(&d, action{Action: "measure", Views: 10, Inquiries: 5, Qualified: 2}, now); err != nil {
		t.Fatal(err)
	}
	if d.MeasuredAt == nil || d.Copy != "审核后的文案" || d.Qualified != 2 || d.Status != "published" {
		t.Fatalf("invalid final status: %+v", d)
	}
}

func TestGuideMediaCanRenderCoverAndVideo(t *testing.T) {
	renderer := NewRenderer("", "")
	if renderer == nil {
		t.Skip("ffmpeg or CJK font unavailable")
	}
	brief := Brief{
		Channel: "xiaohongshu", Title: "外景照准备", Topic: "备拍清单",
		CustomerProfile: "第一次约拍的客户", Scene: "预约前核对日期",
		Proof: "经营者审核后的备拍清单", CTA: "留言索取备拍清单",
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	brief.Format = graphicFormat
	file, err := renderer.render(ctx, t.TempDir(), "cover", generate(brief, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(file)
	if err != nil || !bytes.HasPrefix(image, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("graphic cover is not a PNG: %v", err)
	}
	brief.Format = videoFormat
	file, err = renderer.render(ctx, t.TempDir(), "video", generate(brief, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	video, err := os.ReadFile(file)
	if err != nil || len(video) < 8 || string(video[4:8]) != "ftyp" {
		t.Fatalf("storyboard preview is not an MP4: %v", err)
	}
}

func TestWrapBlock(t *testing.T) {
	if got := wrapBlock("先问 场景再谈报价", 3, 2); got != "先问 \n场景…" {
		t.Errorf("wrapBlock = %q", got)
	}
}

func TestGenerateFormatsWithoutChangingChannelDefaults(t *testing.T) {
	brief := Brief{
		Channel: "xiaohongshu", Title: "外景写真怎么准备", Topic: "拍摄准备", Audience: "准备约拍的人",
		CustomerProfile: "第一次拍摄的客人", Scene: "选衣服时不知怎么搭配", Proof: "预约须知中的准备清单",
		CTA: "留言领取你自己的拍摄清单",
	}
	now := time.Now()
	legacy := generate(brief, now)
	brief.Format = graphicFormat
	graphic := generate(brief, now)
	brief.Format = videoFormat
	video := generate(brief, now)
	if !strings.Contains(legacy.Copy, "第 6 页") || len(legacy.Shots) != 4 || legacy.Format != "" {
		t.Fatalf("changed original Xiaohongshu content: %+v", legacy)
	}
	if !strings.Contains(graphic.Copy, "第 5 页") || !strings.Contains(graphic.Copy, brief.Proof) ||
		len(graphic.Shots) != 0 || !strings.Contains(graphic.ImageBrief, "五页图卡") {
		t.Fatalf("missing graphic sections or design brief: %+v", graphic)
	}
	if !strings.Contains(video.Copy, "30 秒口播稿") || !strings.Contains(video.Copy, "23–30 秒") ||
		len(video.Shots) != 4 || !strings.Contains(video.Copy, brief.CTA) {
		t.Fatalf("missing timed script or storyboard: %+v", video)
	}
}
