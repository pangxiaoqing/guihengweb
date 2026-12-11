// Package inquiry 的询盘状态机（TASK-08）。
//
// 状态取自实际外贸询盘处理流程，五个阶段：
//
//	new       新建，客户刚提交，尚未处理
//	contacted 已联系，已通过邮件/WhatsApp 等渠道触达客户
//	quoted    已报价，已发出正式报价
//	won       已成交，客户确认采购
//	closed    已关闭，无效线索或客户放弃
//
// 另有 spam 状态：由系统或运营判定为垃圾询盘。它不是正常销售流程的一环，
// 因此不出现在流转图里，但允许从任意状态直接标记（判定垃圾是随时可能发生的事）。
package inquiry

import (
	"fmt"

	"dulizhan/internal/errs"
)

// 状态常量。数据库存英文枚举，前端负责翻译显示。
const (
	StatusNew       = "new"
	StatusContacted = "contacted"
	StatusQuoted    = "quoted"
	StatusWon       = "won"
	StatusClosed    = "closed"
	StatusSpam      = "spam"
)

// StatusLabel 是状态的中文显示名，供后端日志与导出使用。
var StatusLabel = map[string]string{
	StatusNew:       "新建",
	StatusContacted: "已联系",
	StatusQuoted:    "已报价",
	StatusWon:       "已成交",
	StatusClosed:    "已关闭",
	StatusSpam:      "垃圾询盘",
}

// allowedTransitions 定义状态流转白名单。
//
// 设计取舍：
//   - new 不能直接跳到 won：没有联系、没有报价就成交，现实里几乎只可能是误操作；
//   - quoted 允许退回 contacted：报价后客户要求重新沟通是常见情况；
//   - closed 允许重开到 new / contacted：客户后来回心转意；
//   - won 只能转 closed：成交后若订单取消，需要能纠正；
//   - spam 不在表里，任何状态都可以标记为 spam（见 CanTransit 的特判）。
var allowedTransitions = map[string][]string{
	StatusNew:       {StatusContacted, StatusClosed},
	StatusContacted: {StatusQuoted, StatusClosed},
	StatusQuoted:    {StatusContacted, StatusWon, StatusClosed},
	StatusWon:       {StatusClosed},
	StatusClosed:    {StatusNew, StatusContacted},
}

// validStatus 是全量合法状态集合，用于入参校验。
var validStatus = map[string]bool{
	StatusNew:       true,
	StatusContacted: true,
	StatusQuoted:    true,
	StatusWon:       true,
	StatusClosed:    true,
	StatusSpam:      true,
}

// IsValidStatus 判断状态值是否合法。
func IsValidStatus(s string) bool { return validStatus[s] }

// CanTransit 判断 from → to 是否允许。
//
// 两条特判：
//   - 相同状态视为无变更，允许（幂等，重复提交同一状态不报错）；
//   - 任意状态可标记为 spam。
//
// spam 是终态标记：纠正时只能回到「未成交」的阶段（new/contacted/closed），
// 不能直接跳到 quoted 或 won——误判为垃圾的询盘要先恢复联系再走正常流程。
func CanTransit(from, to string) bool {
	if from == to {
		return true
	}
	if to == StatusSpam {
		return true
	}
	if from == StatusSpam {
		switch to {
		case StatusNew, StatusContacted, StatusClosed:
			return true
		}
		return false
	}
	for _, s := range allowedTransitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

// TransitError 描述一次被拒绝的状态流转，便于前端给出可读提示。
func TransitError(from, to string) error {
	return fmt.Errorf("%w: 不能从「%s」直接改为「%s」", errs.ErrValidation, labelOr(from), labelOr(to))
}

// labelOr 返回状态中文名，未知状态原样返回。
func labelOr(s string) string {
	if v, ok := StatusLabel[s]; ok {
		return v
	}
	return s
}

// NextStatuses 返回 from 状态可以流转到的状态列表（供前端渲染按钮）。
// 结果与 CanTransit 必须一致，否则前端会给出点不动的按钮。
func NextStatuses(from string) []string {
	if from == StatusSpam {
		return []string{StatusNew, StatusContacted, StatusClosed}
	}
	out := make([]string, 0, len(allowedTransitions[from])+1)
	out = append(out, allowedTransitions[from]...)
	out = append(out, StatusSpam)
	return out
}
