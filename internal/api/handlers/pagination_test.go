package handlers

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestParsePageParams(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name        string
		rawQuery    string
		defaultSize int
		want        PageParams
	}{
		{
			name:        "empty query uses provided default size",
			rawQuery:    "",
			defaultSize: 25,
			want: PageParams{
				Page:     1,
				PageSize: 25,
				Order:    "asc",
			},
		},
		{
			name:        "non-positive default size falls back to 20",
			rawQuery:    "",
			defaultSize: 0,
			want: PageParams{
				Page:     1,
				PageSize: 20,
				Order:    "asc",
			},
		},
		{
			name:        "valid params trimmed and lowercased",
			rawQuery:    "page=3&page_size=50&q=%20%20Alice@Example.COM%20&status=%20active%20&sort=%20created_at%20&order=%20DESC%20",
			defaultSize: 20,
			want: PageParams{
				Page:     3,
				PageSize: 50,
				Query:    "alice@example.com",
				Status:   "active",
				Sort:     "created_at",
				Order:    "desc",
			},
		},
		{
			name:        "page_size above 100 falls back to default",
			rawQuery:    "page_size=101",
			defaultSize: 30,
			want: PageParams{
				Page:     1,
				PageSize: 30,
				Order:    "asc",
			},
		},
		{
			name:        "page_size below 1 falls back to default",
			rawQuery:    "page_size=0",
			defaultSize: 15,
			want: PageParams{
				Page:     1,
				PageSize: 15,
				Order:    "asc",
			},
		},
		{
			name:        "negative page_size falls back to default",
			rawQuery:    "page_size=-5",
			defaultSize: 15,
			want: PageParams{
				Page:     1,
				PageSize: 15,
				Order:    "asc",
			},
		},
		{
			name:        "boundary page_size 1 and 100 accepted",
			rawQuery:    "page_size=100",
			defaultSize: 20,
			want: PageParams{
				Page:     1,
				PageSize: 100,
				Order:    "asc",
			},
		},
		{
			name:        "negative and zero page fall back to 1",
			rawQuery:    "page=-2&order=invalid",
			defaultSize: 20,
			want: PageParams{
				Page:     1,
				PageSize: 20,
				Order:    "asc",
			},
		},
		{
			name:        "zero page falls back to 1",
			rawQuery:    "page=0",
			defaultSize: 20,
			want: PageParams{
				Page:     1,
				PageSize: 20,
				Order:    "asc",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			target := "/items"
			if tc.rawQuery != "" {
				target += "?" + tc.rawQuery
			}
			c.Request = httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)

			got := parsePageParams(c, tc.defaultSize)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parsePageParams() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSlicePage(t *testing.T) {
	items := []int{1, 2, 3, 4, 5}

	tests := []struct {
		name      string
		items     []int
		page      int
		pageSize  int
		wantSlice []int
		wantTotal int
	}{
		{
			name:      "empty slice",
			items:     []int{},
			page:      1,
			pageSize:  10,
			wantSlice: []int{},
			wantTotal: 0,
		},
		{
			name:      "nil slice",
			items:     nil,
			page:      1,
			pageSize:  10,
			wantSlice: []int{},
			wantTotal: 0,
		},
		{
			name:      "first page",
			items:     items,
			page:      1,
			pageSize:  2,
			wantSlice: []int{1, 2},
			wantTotal: 5,
		},
		{
			name:      "partial last page",
			items:     items,
			page:      3,
			pageSize:  2,
			wantSlice: []int{5},
			wantTotal: 5,
		},
		{
			name:      "out of range page returns empty slice with total",
			items:     items,
			page:      4,
			pageSize:  2,
			wantSlice: []int{},
			wantTotal: 5,
		},
		{
			name:      "non-positive page and pageSize clamp to defaults",
			items:     items,
			page:      0,
			pageSize:  0,
			wantSlice: []int{1, 2, 3, 4, 5},
			wantTotal: 5,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotSlice, gotTotal := slicePage(tc.items, tc.page, tc.pageSize)
			if gotTotal != tc.wantTotal {
				t.Fatalf("slicePage() total = %d, want %d", gotTotal, tc.wantTotal)
			}
			if !reflect.DeepEqual(gotSlice, tc.wantSlice) {
				t.Fatalf("slicePage() slice = %v, want %v", gotSlice, tc.wantSlice)
			}
		})
	}
}
