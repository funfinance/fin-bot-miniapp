package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fin-bot-miniapp/internal/model"
	"fin-bot-miniapp/internal/service"
)

type stubExpenseRepo struct {
	created []*model.Expense
}

func (s *stubExpenseRepo) Create(e *model.Expense) error {
	e.ID = uint(len(s.created) + 1)
	s.created = append(s.created, e)
	return nil
}
func (s *stubExpenseRepo) GetByUserID(int64, int) ([]*model.Expense, error) { return s.created, nil }
func (s *stubExpenseRepo) GetByUserIDAndDateRange(int64, time.Time, time.Time) ([]*model.Expense, error) {
	return s.created, nil
}
func (s *stubExpenseRepo) GetByUserIDLedgerIDAndDateRange(int64, uint, time.Time, time.Time) ([]*model.Expense, error) {
	return s.created, nil
}
func (s *stubExpenseRepo) GetMostRecent(int64) (*model.Expense, error) {
	return nil, errors.New("not found")
}
func (s *stubExpenseRepo) Delete(uint, int64) error          { return nil }
func (s *stubExpenseRepo) GetYears(int64) ([]int, error)     { return nil, nil }
func (s *stubExpenseRepo) GetMonths(int64, int) ([]int, error) { return nil, nil }
func (s *stubExpenseRepo) GetByYearMonth(int64, int, int) ([]*model.Expense, error) {
	return nil, nil
}
func (s *stubExpenseRepo) Update(*model.Expense) error { return nil }

type stubLedgerRepo struct {
	ledgers []*model.Ledger
}

func (s *stubLedgerRepo) GetByUserID(uid int64) ([]*model.Ledger, error) {
	return s.GetActiveByUserID(uid)
}
func (s *stubLedgerRepo) GetActiveByUserID(uid int64) ([]*model.Ledger, error) {
	var out []*model.Ledger
	for _, l := range s.ledgers {
		if l.UserID == uid && l.Active {
			out = append(out, l)
		}
	}
	return out, nil
}
func (s *stubLedgerRepo) GetByUserIDAndCode(int64, string) (*model.Ledger, error) {
	return nil, errors.New("not found")
}
func (s *stubLedgerRepo) GetDefaultByUserID(int64) (*model.Ledger, error) {
	return nil, errors.New("not found")
}
func (s *stubLedgerRepo) GetByID(uint) (*model.Ledger, error) { return nil, errors.New("not found") }
func (s *stubLedgerRepo) Create(*model.Ledger) error          { return nil }
func (s *stubLedgerRepo) Upsert(*model.Ledger) error          { return nil }
func (s *stubLedgerRepo) SetDefault(int64, uint) error        { return nil }

type stubRateRepo struct {
	rates map[string]*model.ExchangeRate
}

func (s *stubRateRepo) Upsert(r *model.ExchangeRate) error {
	s.rates[r.Currency] = r
	return nil
}
func (s *stubRateRepo) GetByCurrency(c string) (*model.ExchangeRate, error) {
	r, ok := s.rates[c]
	if !ok {
		return nil, errors.New("not found")
	}
	return r, nil
}
func (s *stubRateRepo) GetAll() ([]*model.ExchangeRate, error) {
	out := make([]*model.ExchangeRate, 0, len(s.rates))
	for _, r := range s.rates {
		out = append(out, r)
	}
	return out, nil
}

func TestCORSMiddleware_AllowsPUT(t *testing.T) {
	req := httptest.NewRequest(http.MethodOptions, "/api/expenses/1", nil)
	w := httptest.NewRecorder()

	CORSMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).ServeHTTP(w, req)

	methods := w.Header().Get("Access-Control-Allow-Methods")
	if !strings.Contains(methods, "PUT") {
		t.Errorf("Expected PUT in Access-Control-Allow-Methods, got %q", methods)
	}
}

func TestValidAmount(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0, -10} {
		if validAmount(v) {
			t.Errorf("Expected validAmount(%v) to be false", v)
		}
	}
	if !validAmount(12.34) {
		t.Error("Expected validAmount(12.34) to be true")
	}
}

func TestParseDateRangeRejectsReversed(t *testing.T) {
	if _, _, err := parseDateRange("2025-05-10", "2025-05-01"); err == nil {
		t.Error("Expected error when start date is after end date")
	}
	start, end, err := parseDateRange("2025-05-01", "2025-05-01")
	if err != nil {
		t.Fatalf("Unexpected error: %v", err)
	}
	if end.Before(start) {
		t.Error("Expected end >= start")
	}
}

func TestSanitizeExcelString(t *testing.T) {
	cases := map[string]string{
		"":           "",
		"Lunch":      "Lunch",
		"=CMD|'a'!b": "'=CMD|'a'!b",
		"+1+1":       "'+1+1",
		"-5":         "'-5",
		"@SUM(A1)":   "'@SUM(A1)",
		"\tfoo":      "'\tfoo",
		"\rbar":      "'\rbar",
	}
	for in, want := range cases {
		if got := sanitizeExcelString(in); got != want {
			t.Errorf("sanitizeExcelString(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPostExpense_OwnershipAndContentType(t *testing.T) {
	expRepo := &stubExpenseRepo{}
	ledgerRepo := &stubLedgerRepo{
		ledgers: []*model.Ledger{
			{ID: 1, UserID: 100, Code: "personal", Active: true},
			{ID: 2, UserID: 200, Code: "other", Active: true},
		},
	}
	rateRepo := &stubRateRepo{rates: map[string]*model.ExchangeRate{"USD": {Currency: "USD", RateToBase: 0.01}}}
	rateSvc := service.NewRateService(rateRepo, time.Hour, "", "JPY", []string{"USD"})
	h := &handlers{
		expenseService: service.NewExpenseService(expRepo, rateSvc),
		ledgerService:  service.NewLedgerService(ledgerRepo),
		rateService:    rateSvc,
	}

	makeReq := func(body any) *http.Request {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/expenses", bytes.NewReader(b))
		ctx := context.WithValue(req.Context(), contextUserID, int64(100))
		ctx = context.WithValue(ctx, contextUsername, "alice")
		return req.WithContext(ctx)
	}

	// Reject another user's ledger ID
	w1 := httptest.NewRecorder()
	h.PostExpense(w1, makeReq(PostExpenseRequest{
		LedgerID: 2, Type: "expense", Amount: 10, Currency: "USD", Date: "2025-05-01",
	}))
	if w1.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 for unowned ledger_id, got %d", w1.Code)
	}

	// Succeed for owned ledger ID and preserve JSON Content-Type on 201
	w2 := httptest.NewRecorder()
	h.PostExpense(w2, makeReq(PostExpenseRequest{
		LedgerID: 1, Type: "expense", Amount: 10, Currency: "USD", Date: "2025-05-01",
	}))
	if w2.Code != http.StatusCreated {
		t.Fatalf("Expected 201, got %d (%s)", w2.Code, w2.Body.String())
	}
	if ct := w2.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Expected Content-Type application/json on 201, got %q", ct)
	}
}
