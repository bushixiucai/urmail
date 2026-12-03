package webmail

import (
	"strings"
	"testing"
)

func TestParseUAClassAndViewportBucket(t *testing.T) {
	if ParseUAClass("MOBILE") != UAClassMobile {
		t.Fatal("mobile")
	}
	if ParseUAClass("tablet") != UAClassTablet {
		t.Fatal("tablet")
	}
	if ParseUAClass("") != UAClassDesktop {
		t.Fatal("default desktop")
	}
	if ViewportBucket(375) != "narrow" || ViewportBucket(800) != "medium" || ViewportBucket(1200) != "wide" {
		t.Fatal("buckets")
	}
	if ParseViewportWidth("-1") != 0 || ParseViewportWidth("abc") != 0 {
		t.Fatal("bad width")
	}
}

func TestAdaptHTMLRewritesFixedWidths(t *testing.T) {
	in := `<table width="600" style="width:600px"><tr><td width="600"><div style="width: 600px; color:red">hello</div></td></tr></table>`
	out := AdaptHTMLForViewport(in, Viewport{UAClass: "mobile", Width: 375})
	if strings.Count(out, "width:min(100%, 600px)") != 2 {
		t.Fatalf("fixed widths lost their original cap: %s", out)
	}
	if !strings.Contains(out, "urmail-vp-narrow") || !strings.Contains(out, "urmail-ua-mobile") {
		t.Fatalf("breakpoint class missing: %s", out)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("content lost: %s", out)
	}
}

func TestAdaptHTMLLeavesSmallWidths(t *testing.T) {
	in := `<img width="16" style="width:16px" alt="x">`
	out := AdaptHTMLForViewport(in, Viewport{Width: 1200})
	if !strings.Contains(out, `width="16"`) {
		t.Fatalf("small attr width rewritten: %s", out)
	}
	if !strings.Contains(out, "width:16px") {
		t.Fatalf("small style width rewritten: %s", out)
	}
	if !strings.Contains(out, "urmail-vp-wide") {
		t.Fatalf("wide bucket missing: %s", out)
	}
}

func TestAdaptHTMLPreservesImageSizeInFluidCells(t *testing.T) {
	in := `<table width="600"><tr><td><img width="204" height="204" style="height:204px;width:100%"><img width="20" height="20" style="height:20px;width:100%"></td></tr></table>`
	out := AdaptHTMLForViewport(in, Viewport{Width: 950})
	for _, want := range []string{
		`width="204" height="204" style="width:204px;max-width:100%;height:auto"`,
		`width="20" height="20" style="width:20px;max-width:100%;height:auto"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s in %s", want, out)
		}
	}
}

func TestAdaptHTMLPreservesInfuraContentWidth(t *testing.T) {
	in := `<div style="max-width:550px;margin:0 auto"><table width="100%"><tr><td>Body</td></tr></table></div>`
	for _, width := range []int{375, 955} {
		out := AdaptHTMLForViewport(in, Viewport{Width: width})
		if !strings.Contains(out, "max-width:min(100%, 550px);margin:0 auto") {
			t.Fatalf("sender cap or centering missing at %dpx: %s", width, out)
		}
	}
}
