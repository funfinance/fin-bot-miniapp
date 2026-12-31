package service

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"fin-bot-miniapp/internal/logger"
	"fin-bot-miniapp/internal/model"
	"fin-bot-miniapp/internal/repository"
)

type RecurringService struct {
	repo        repository.RecurringExpenseRepository
	expenseRepo repository.ExpenseRepository
	rateService *RateService
}

func NewRecurringService(repo repository.RecurringExpenseRepository, expenseRepo repository.ExpenseRepository, rateService *RateService) *RecurringService {
	return &RecurringService{
		repo:        repo,
		expenseRepo: expenseRepo,
		rateService: rateService,
	}
}

func (s *RecurringService) Create(r *model.RecurringExpense, initialDate time.Time) error {
	now := time.Now()

	next, err := nextTrigger(r.Frequency, r.Days, now)
	if err != nil {
		return fmt.Errorf("calculate next trigger: %w", err)
	}
	// Validate currency conversion before persisting the rule so invalid currencies leave no orphan record.
	if _, err := s.rateService.ConvertToBase(r.Amount, r.Currency); err != nil {
		return fmt.Errorf("convert currency: %w", err)
	}
	r.NextTriggerAt = next
	r.LastTriggeredAt = &initialDate

	if err := s.repo.Create(r); err != nil {
		return err
	}

	if err := s.createExpense(r, initialDate); err != nil {
		return err
	}

	logger.Info("Created recurring for user %d: %.2f %s every %s (days: %s), next: %s",
		r.UserID, r.Amount, r.Currency, r.Frequency, r.Days, r.NextTriggerAt.Format("2006-01-02"))
	return nil
}

func (s *RecurringService) GetActiveByUserID(userID int64) ([]*model.RecurringExpense, error) {
	return s.repo.GetActiveByUserID(userID)
}

func (s *RecurringService) Update(userID int64, id uint, r *model.RecurringExpense) error {
	next, err := nextTrigger(r.Frequency, r.Days, time.Now())
	if err != nil {
		return fmt.Errorf("calculate next trigger: %w", err)
	}
	r.ID = id
	r.UserID = userID
	r.NextTriggerAt = next
	if err := s.repo.Update(r); err != nil {
		return err
	}
	logger.Info("Updated recurring id=%d user=%d freq=%s days=%s next=%s",
		id, userID, r.Frequency, r.Days, next.Format("2006-01-02"))
	return nil
}

func (s *RecurringService) Deactivate(id uint, userID int64) error {
	if err := s.repo.Deactivate(id, userID); err != nil {
		return err
	}
	logger.Info("Deactivated recurring id=%d user=%d", id, userID)
	return nil
}

// Start runs the daily scheduler. Blocks until ctx is cancelled.
func (s *RecurringService) Start(ctx context.Context) {
	logger.Info("RecurringService: scheduler started")
	for {
		now := time.Now()
		next := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
		logger.Info("RecurringService: next scan at %s", next.Format("2006-01-02 15:04:05"))
		select {
		case <-ctx.Done():
			logger.Info("RecurringService: scheduler stopped")
			return
		case <-time.After(time.Until(next)):
			s.runOnce(time.Now())
		}
	}
}

func (s *RecurringService) runOnce(now time.Time) {
	due, err := s.repo.GetDue(now)
	if err != nil {
		logger.Error("RecurringService: fetch due records: %v", err)
		return
	}
	if len(due) > 0 {
		logger.Info("RecurringService: daily scan — %d due record(s)", len(due))
	}
	for _, r := range due {
		if err := s.trigger(r, now); err != nil {
			logger.Error("RecurringService: trigger id=%d: %v", r.ID, err)
		}
	}
}

func (s *RecurringService) trigger(r *model.RecurringExpense, now time.Time) error {
	next, err := nextTrigger(r.Frequency, r.Days, now)
	if err != nil {
		return fmt.Errorf("calculate next trigger: %w", err)
	}
	if err := s.createExpense(r, now); err != nil {
		return err
	}
	if err := s.repo.UpdateTrigger(r.ID, now, next); err != nil {
		return fmt.Errorf("update trigger: %w", err)
	}

	logger.Info("RecurringService: triggered id=%d user=%d amount=%.2f %s next=%s", r.ID, r.UserID, r.Amount, r.Currency, next.Format("2006-01-02"))
	return nil
}

func (s *RecurringService) createExpense(r *model.RecurringExpense, now time.Time) error {
	amountInBase, err := s.rateService.ConvertToBase(r.Amount, r.Currency)
	if err != nil {
		return fmt.Errorf("convert currency: %w", err)
	}
	expenseDate := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	expense := &model.Expense{
		UserID:       r.UserID,
		Username:     r.Username,
		LedgerID:     r.LedgerID,
		Type:         r.Type,
		Amount:       r.Amount,
		Currency:     r.Currency,
		AmountInBase: amountInBase,
		Category:     r.Category,
		Description:  r.Description,
		ExpenseDate:  expenseDate,
	}
	if err := s.expenseRepo.Create(expense); err != nil {
		return fmt.Errorf("create expense: %w", err)
	}
	return nil
}

// nextTrigger returns the next trigger time after `after`.
// frequency: "weekly" or "monthly"
// days: comma-separated ints (weekday 0-6 or month day 1-31)
func nextTrigger(frequency, days string, after time.Time) (time.Time, error) {
	parsed, err := parseDays(days)
	if err != nil {
		return time.Time{}, err
	}

	switch frequency {
	case "weekly":
		for _, d := range parsed {
			if d < 0 || d > 6 {
				return time.Time{}, fmt.Errorf("weekly day must be 0-6, got %d", d)
			}
		}
		return nextWeeklyTrigger(parsed, after), nil
	case "monthly":
		for _, d := range parsed {
			if d < 1 || d > 31 {
				return time.Time{}, fmt.Errorf("monthly day must be 1-31, got %d", d)
			}
		}
		return nextMonthlyTrigger(parsed, after), nil
	default:
		return time.Time{}, fmt.Errorf("unknown frequency: %s", frequency)
	}
}

func nextWeeklyTrigger(weekdays []int, after time.Time) time.Time {
	sorted := append([]int(nil), weekdays...)
	sort.Ints(sorted)
	afterWeekday := int(after.Weekday())
	for _, wd := range sorted {
		if wd > afterWeekday {
			return midnight(after.AddDate(0, 0, wd-afterWeekday))
		}
	}
	// wrap to next week
	daysToNextSunday := 7 - afterWeekday
	return midnight(after.AddDate(0, 0, daysToNextSunday+sorted[0]))
}

func nextMonthlyTrigger(monthDays []int, after time.Time) time.Time {
	sorted := append([]int(nil), monthDays...)
	sort.Ints(sorted)
	loc := after.Location()
	afterDay := after.Day()
	curLast := time.Date(after.Year(), after.Month()+1, 0, 0, 0, 0, 0, loc).Day()
	for _, d := range sorted {
		// Compare against the clamped day in the current month to avoid re-triggering on the last day of shorter months.
		c := min(d, curLast)
		if c > afterDay {
			return time.Date(after.Year(), after.Month(), c, 0, 0, 0, 0, loc)
		}
	}
	// wrap to next month
	nextMonth := after.Month() + 1
	nextYear := after.Year()
	if nextMonth > 12 {
		nextMonth = 1
		nextYear++
	}
	return clampedMonthDay(nextYear, nextMonth, sorted[0], loc)
}

// clampedMonthDay returns midnight of year/month/day, clamping to last day of month if needed.
func clampedMonthDay(year int, month time.Month, day int, loc *time.Location) time.Time {
	lastDay := time.Date(year, month+1, 0, 0, 0, 0, 0, loc).Day()
	if day > lastDay {
		day = lastDay
	}
	return time.Date(year, month, day, 0, 0, 0, 0, loc)
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func parseDays(days string) ([]int, error) {
	parts := strings.Split(days, ",")
	var result []int
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, fmt.Errorf("invalid day value %q", p)
		}
		result = append(result, n)
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("days must not be empty")
	}
	return result, nil
}
