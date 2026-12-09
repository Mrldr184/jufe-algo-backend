package http

// R30-1（解引用）: POST /api/problems/resolve 的 urls 是可选数组，生成类型是
// *[]string。handler 必须把 nil 当作"没提供"（只给 text 是合法请求），
// 不能把指针直接当切片用；显式给的数组要按顺序原样解析。

import (
	"context"
	"testing"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
)

// newResolveHandler wires the real resolver with a fixed principal (no DB needed).
func newResolveHandler() *Handler {
	return New(nil, nil, nil, nil, app.NewResolveService(),
		func(context.Context) (app.Principal, error) {
			return app.Principal{UserID: "01930000-0000-7000-8000-000000000001", Role: "STUDENT"}, nil
		},
		clock.System{})
}

func TestPostProblemsResolveOptionalUrls(t *testing.T) {
	h := newResolveHandler()
	ctx := context.Background()

	// 1) urls 缺省（nil 指针）+ 只有文本 → 200，1 条；nil 不能变成 panic / 400。
	text := "https://codeforces.com/problemset/problem/1/A"
	single, err := h.PostProblemsResolve(ctx, privateapi.PostProblemsResolveRequestObject{
		Body: &privateapi.ProblemResolveRequest{Text: &text},
	})
	if err != nil {
		t.Fatalf("text-only resolve error = %v, want 200", err)
	}
	ok := single.(privateapi.PostProblemsResolve200JSONResponse)
	if len(ok.Items) != 1 || ok.Items[0].Input != text || !ok.Items[0].Recognized {
		t.Fatalf("text-only items = %+v, want one recognized %q", ok.Items, text)
	}

	// 2) urls 显式给数组 + 无 text → 按输入顺序逐条解析。
	urls := []string{
		"https://codeforces.com/problemset/problem/4/A",
		"不是链接",
	}
	fromUrls, err := h.PostProblemsResolve(ctx, privateapi.PostProblemsResolveRequestObject{
		Body: &privateapi.ProblemResolveRequest{Urls: &urls},
	})
	if err != nil {
		t.Fatalf("urls-only resolve error = %v, want 200", err)
	}
	items := fromUrls.(privateapi.PostProblemsResolve200JSONResponse).Items
	if len(items) != 2 {
		t.Fatalf("urls-only items = %d, want 2", len(items))
	}
	if items[0].Input != urls[0] || !items[0].Recognized {
		t.Fatalf("item[0] = %+v, want recognized %q", items[0], urls[0])
	}
	if items[1].Input != urls[1] || items[1].Recognized {
		t.Fatalf("item[1] = %+v, want unrecognized %q", items[1], urls[1])
	}

	// 3) 两个都缺省 / urls 显式空数组 → 400 INVALID_ARGUMENT（不是 500）。
	for _, body := range []*privateapi.ProblemResolveRequest{
		{},
		{Urls: &[]string{}},
	} {
		_, err := h.PostProblemsResolve(ctx, privateapi.PostProblemsResolveRequestObject{Body: body})
		perr := problem.AsError(err)
		if perr == nil || perr.Status != 400 || perr.Code != problem.InvalidArgument {
			t.Fatalf("empty resolve err = %v, want 400 INVALID_ARGUMENT", err)
		}
	}
}
