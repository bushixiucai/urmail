package handlers

import (
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// PageParams holds validated server-side pagination and filter parameters.
type PageParams struct {
	Page     int
	PageSize int
	Query    string
	Status   string
	Sort     string
	Order    string
}

func parsePageParams(c *gin.Context, defaultSize int) PageParams {
	if defaultSize <= 0 {
		defaultSize = 20
	}
	page := 1
	if raw := strings.TrimSpace(c.Query("page")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 1 {
			page = v
		}
	}
	size := defaultSize
	if raw := strings.TrimSpace(c.Query("page_size")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 1 && v <= 100 {
			size = v
		}
	}
	order := strings.ToLower(strings.TrimSpace(c.Query("order")))
	if order != "asc" && order != "desc" {
		order = "asc"
	}
	return PageParams{
		Page:     page,
		PageSize: size,
		Query:    strings.ToLower(strings.TrimSpace(c.Query("q"))),
		Status:   strings.TrimSpace(c.Query("status")),
		Sort:     strings.TrimSpace(c.Query("sort")),
		Order:    order,
	}
}

func slicePage[T any](items []T, page, pageSize int) ([]T, int) {
	total := len(items)
	if pageSize <= 0 {
		pageSize = 20
	}
	if page <= 0 {
		page = 1
	}
	start := (page - 1) * pageSize
	if start >= total {
		return []T{}, total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return items[start:end], total
}
