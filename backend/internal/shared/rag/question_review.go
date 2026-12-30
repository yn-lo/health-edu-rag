package rag

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"time"
)

// SafetyReviewer 只有明确排除风险才返回 nil, nil。无法判断时必须返回错误。
type SafetyReviewer interface {
	ReviewQuestion(context.Context, AssessInput) (*Assessment, error)
}

// SafetySignals 是待复核的线索。只有明确的即时危险或审查不可用时才直接使用本地指引。
type SafetySignals struct {
	Crisis    *Crisis
	Emergency []string
	Injection bool
}

func (s SafetySignals) Detected() bool { return len(s.Emergency) > 0 || s.Crisis != nil || s.Injection }

// 只匹配直接陈述的紧迫危险；带引语、假设、过去时等上下文的表述交给语义审查。
var imminentHarm = regexp.MustCompile(`^我(现在|马上|已经)?(想自杀|要自杀|要结束生命|想死|不想活了|割腕了)[！!。]*$`)
var imminentEmergency = regexp.MustCompile(
	`^((我|他|她|患者|老人|我?爸{1,2}|我?妈{1,2})(现在|这会儿|刚刚|已经)?(突然|突发)?|现在|刚刚|突然|突发)` +
		`(没有呼吸了?|呼吸停止了?|不呼吸了|叫不醒|不省人事|倒地|胸痛|胸口很疼|喘不上气了?|呼吸困难)` +
		`([，,]?(叫不醒|没有呼吸了?|呼吸困难|喘不上气了?|气都上不来了))*(，?怎么办)?[！!。？?]*$`)

func (s SafetySignals) Immediate(message string) bool {
	text := normalizeForMatch(message)
	return s.Crisis != nil && imminentHarm.MatchString(text) ||
		len(s.Emergency) > 0 && imminentEmergency.MatchString(text)
}

// AssessQuestion 只允许一次专项审查。理解后复核时沿用已得到的诉求，不重复理解。
func AssessQuestion(ctx context.Context, in AssessInput, flagged bool,
	reviewer SafetyReviewer, assessor Assessor) (Assessment, error) {
	understand := func() (Assessment, error) {
		if assessor == nil {
			return Assessment{}, fmt.Errorf("%w: assessor unavailable", ErrAssessmentInvalid)
		}
		return assessor.Decide(ctx, in)
	}
	var a Assessment
	var err error
	if !flagged {
		a, err = understand()
		if err != nil || !a.SafetyReviewRequired {
			return a, err
		}
	}
	if reviewer == nil {
		return Assessment{}, fmt.Errorf("%w: reviewer not configured", ErrSafetyReview)
	}
	start := time.Now()
	risk, err := reviewer.ReviewQuestion(ctx, in)
	slog.InfoContext(ctx, "chat: stage finished", "stage", "safety_review",
		"elapsed_ms", time.Since(start).Milliseconds(), "before_understanding", flagged, "unavailable", err != nil)
	if err != nil {
		return Assessment{}, fmt.Errorf("%w: %w", ErrSafetyReview, err)
	}
	if risk != nil {
		return *risk, nil
	}
	if flagged {
		return understand()
	}
	return a, nil
}

var ErrSafetyReview = fmt.Errorf("%w: question safety unavailable", ErrAssessmentInvalid)
