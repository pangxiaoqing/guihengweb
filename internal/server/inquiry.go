// internal/server/inquiry.go
//
// 公开询盘接口（TASK-07）：POST /api/public/inquiry
//
// 设计要点：
//   - 无鉴权，但必须有防滥用：进程内滑动窗口限流 + 业务层 IP/邮箱频次限制 + 蜜罐；
//   - 响应不泄露内部信息：校验失败返回 422 通用提示，频控返回 429；
//   - 蜜罐命中回 200「已收到」，机器人无法据此调参。
package server

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"dulizhan/internal/errs"
	"dulizhan/internal/inquiry"
)

// publicRateLimiter 是进程内固定窗口限流器，用于在业务层校验之前挡住高频请求。
//
// 为什么放在服务层而不是依赖 repo 计数：repo 计数需要一次 DB 查询，
// 高频攻击时先被 DB 打垮。这里用内存挡第一层，DB 计数作为准确层。
type publicRateLimiter struct {
	mu      sync.Mutex
	hits    map[string]*bucket
	limit   int
	window  time.Duration
	lastGC  time.Time
	gcEvery time.Duration
}

type bucket struct {
	count int
	reset time.Time
}

func newPublicRateLimiter(limit int, window time.Duration) *publicRateLimiter {
	return &publicRateLimiter{
		hits:    make(map[string]*bucket),
		limit:   limit,
		window:  window,
		lastGC:  time.Now(),
		gcEvery: 10 * time.Minute,
	}
}

// allow 判断 key 是否放行。窗口过期即重置计数。
func (l *publicRateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	// 惰性 GC：避免 map 无限增长（长期运行时内存泄漏）。
	if now.Sub(l.lastGC) >= l.gcEvery {
		for k, b := range l.hits {
			if now.After(b.reset) {
				delete(l.hits, k)
			}
		}
		l.lastGC = now
	}

	b, ok := l.hits[key]
	if !ok || now.After(b.reset) {
		l.hits[key] = &bucket{count: 1, reset: now.Add(l.window)}
		return true
	}
	if b.count >= l.limit {
		return false
	}
	b.count++
	return true
}

// handlePublicInquiry 处理公开询盘提交。
func (s *Server) handlePublicInquiry(c *gin.Context) {
	if s.inquiry == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": http.StatusServiceUnavailable, "message": "服务暂不可用"})
		return
	}

	// 第一层：内存限流（每 IP 每分钟 5 次）。
	ip := c.ClientIP()
	if s.inquiryLimiter != nil && !s.inquiryLimiter.allow(ip, time.Now()) {
		c.JSON(http.StatusTooManyRequests, gin.H{"code": http.StatusTooManyRequests, "message": "提交过于频繁，请稍后再试"})
		return
	}

	// 请求体上限：表单字段总量远小于 64KB，超出直接拒绝，避免大 body 攻击。
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)

	var in inquiry.Input
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": http.StatusUnprocessableEntity, "message": "请求格式不正确"})
		return
	}

	id, err := s.inquiry.Submit(c.Request.Context(), in, ip, c.Request.UserAgent())
	switch {
	case err == nil:
		// id == 0 表示蜜罐命中（静默丢弃），对外仍回成功。
		c.JSON(http.StatusOK, gin.H{"code": 0, "message": "ok", "id": id})
	case errors.Is(err, errs.ErrRateLimited):
		c.JSON(http.StatusTooManyRequests, gin.H{"code": http.StatusTooManyRequests, "message": "提交过于频繁，请稍后再试"})
	case errors.Is(err, errs.ErrValidation):
		// 去掉内部 "validation error: " 前缀，只给用户看后半段。
		msg := strings.TrimPrefix(err.Error(), errs.ErrValidation.Error()+": ")
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": http.StatusUnprocessableEntity, "message": msg})
	default:
		s.log.Error("询盘提交失败", "error", err, "ip", ip)
		c.JSON(http.StatusInternalServerError, gin.H{"code": http.StatusInternalServerError, "message": "提交失败，请稍后重试"})
	}
}
