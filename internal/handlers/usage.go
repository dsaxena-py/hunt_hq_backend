package handlers

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// UsageHandler reports what Claude has cost, for admins.
type UsageHandler struct{ DB *gorm.DB }

type usageTotals struct {
	Calls            int64   `json:"calls"`
	BatchCalls       int64   `json:"batch_calls"`
	CostUSD          float64 `json:"cost_usd"`
	InputTokens      int64   `json:"input_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	Users            int64   `json:"users"`
}

type usageByKind struct {
	Kind       string  `json:"kind"`
	Calls      int64   `json:"calls"`
	CostUSD    float64 `json:"cost_usd"`
	AvgCostUSD float64 `json:"avg_cost_usd"`
}

type usageByUser struct {
	Email   string  `json:"email"`
	Calls   int64   `json:"calls"`
	CostUSD float64 `json:"cost_usd"`
}

type usageByDay struct {
	Day     string  `json:"day"`
	CostUSD float64 `json:"cost_usd"`
}

// Get returns Claude spend for the last `days` days (default 30, at most
// 365): totals, by kind of call, by day and the 50 costliest users.
func (h *UsageHandler) Get(c *gin.Context) {
	days, _ := strconv.Atoi(c.DefaultQuery("days", "30"))
	if days < 1 || days > 365 {
		days = 30
	}
	since := time.Now().AddDate(0, 0, -days)
	db := h.DB.WithContext(c.Request.Context())

	var total usageTotals
	err := db.Raw(`SELECT count(*) AS calls, count(*) FILTER (WHERE batch) AS batch_calls,
		coalesce(sum(cost_micros), 0) / 1e6 AS cost_usd,
		coalesce(sum(input_tokens), 0) AS input_tokens, coalesce(sum(cache_read_tokens), 0) AS cache_read_tokens,
		coalesce(sum(cache_write_tokens), 0) AS cache_write_tokens, coalesce(sum(output_tokens), 0) AS output_tokens,
		count(DISTINCT user_id) AS users
		FROM claude_usages WHERE created_at >= ?`, since).Scan(&total).Error
	if err != nil {
		dbError(c, err)
		return
	}
	var kinds []usageByKind
	if err := db.Raw(`SELECT kind, count(*) AS calls, sum(cost_micros) / 1e6 AS cost_usd, avg(cost_micros) / 1e6 AS avg_cost_usd
		FROM claude_usages WHERE created_at >= ? GROUP BY kind ORDER BY cost_usd DESC`, since).Scan(&kinds).Error; err != nil {
		dbError(c, err)
		return
	}
	var users []usageByUser
	if err := db.Raw(`SELECT coalesce(u.email, '(deleted account)') AS email, count(*) AS calls, sum(cu.cost_micros) / 1e6 AS cost_usd
		FROM claude_usages cu LEFT JOIN users u ON u.id = cu.user_id
		WHERE cu.created_at >= ? GROUP BY u.email ORDER BY cost_usd DESC LIMIT 50`, since).Scan(&users).Error; err != nil {
		dbError(c, err)
		return
	}
	var byDay []usageByDay
	if err := db.Raw(`SELECT to_char(date_trunc('day', created_at), 'YYYY-MM-DD') AS day, sum(cost_micros) / 1e6 AS cost_usd
		FROM claude_usages WHERE created_at >= ? GROUP BY 1 ORDER BY 1`, since).Scan(&byDay).Error; err != nil {
		dbError(c, err)
		return
	}
	perUser := 0.0
	if total.Users > 0 {
		perUser = total.CostUSD / float64(total.Users)
	}
	c.JSON(http.StatusOK, gin.H{
		"days": days, "total": total, "per_user_usd": perUser,
		"by_kind": nonNil(kinds), "by_user": nonNil(users), "by_day": nonNil(byDay),
	})
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
