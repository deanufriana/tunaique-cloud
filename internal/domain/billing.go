package domain

import (
	"fmt"
	"time"
	"uuid"
)

type BillingPlanCode string

const (
	BillingPlanStarter BillingPlanCode = "starter"
	BillingPlanBranch  BillingPlanCode = "branch"
)

type BillingCycle string

const (
	BillingCycleMonthly BillingCycle = "monthly"
	BillingCycleAnnual  BillingCycle = "annual"
)

type BillingOrderStatus string

const (
	BillingStatusPending  BillingOrderStatus = "pending"
	BillingStatusPaid     BillingOrderStatus = "paid"
	BillingStatusExpired  BillingOrderStatus = "expired"
	BillingStatusFailed   BillingOrderStatus = "failed"
	BillingStatusRefunded BillingOrderStatus = "refunded"
)

// Default server-side IDR progressive pricing catalog.
// Never trust prices sent by the client.
//   - 1–2 terminals: BaseMonthlyIDR (99.000/mo)
//   - 3rd terminal: +Tier2SeatIDR (59.000/mo)
//   - 4th+ terminal: +Tier3SeatIDR (39.000/mo each)
//   - Annual: monthly * AnnualMonths (default 10 = save 2 months)
const (
	StarterBaseSeats    = 2
	DefaultBaseMonthly  = 99_000
	DefaultTier2SeatIDR = 59_000
	DefaultTier3SeatIDR = 39_000
	DefaultAnnualMonths = 10
)

type BillingPricing struct {
	BaseMonthlyIDR int64
	Tier2SeatIDR   int64
	Tier3SeatIDR   int64
	AnnualMonths   int
}

func DefaultBillingPricing() BillingPricing {
	return BillingPricing{
		BaseMonthlyIDR: DefaultBaseMonthly,
		Tier2SeatIDR:   DefaultTier2SeatIDR,
		Tier3SeatIDR:   DefaultTier3SeatIDR,
		AnnualMonths:   DefaultAnnualMonths,
	}
}

func (p BillingPricing) WithDefaults() BillingPricing {
	def := DefaultBillingPricing()
	if p.BaseMonthlyIDR <= 0 {
		p.BaseMonthlyIDR = def.BaseMonthlyIDR
	}
	if p.Tier2SeatIDR <= 0 {
		p.Tier2SeatIDR = def.Tier2SeatIDR
	}
	if p.Tier3SeatIDR <= 0 {
		p.Tier3SeatIDR = def.Tier3SeatIDR
	}
	if p.AnnualMonths <= 0 || p.AnnualMonths > 12 {
		p.AnnualMonths = def.AnnualMonths
	}
	return p
}

// MonthlyTotal returns the monthly IDR price for extraSeats beyond StarterBaseSeats (2).
func (p BillingPricing) MonthlyTotal(extraSeats int) int64 {
	p = p.WithDefaults()
	total := p.BaseMonthlyIDR
	if extraSeats >= 1 {
		total += p.Tier2SeatIDR
	}
	if extraSeats >= 2 {
		total += int64(extraSeats-1) * p.Tier3SeatIDR
	}
	return total
}

type BillingOrder struct {
	ID               uuid.UUID
	OrderCode        string
	StoreID          uuid.UUID
	CreatedByUserID  uuid.UUID
	PlanCode         BillingPlanCode
	Cycle            BillingCycle
	Months           int
	DeviceSeats      int
	AmountIDR        int64
	Status           BillingOrderStatus
	Provider         string
	ProviderRef      string
	PaymentType      string
	SnapToken        string
	PaymentURL       string
	NewStoreName     string
	NewStoreTimezone string
	CreatedStoreID   *uuid.UUID
	IsSeatAddon      bool
	PaidAt           *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// BillingOrderItem represents one branch included in a combined multi-branch renewal order.
type BillingOrderItem struct {
	ID          int64
	OrderID     uuid.UUID
	StoreID     uuid.UUID
	DeviceSeats int
	AmountIDR   int64
	CreatedAt   time.Time
}

type BillingQuote struct {
	PlanCode    BillingPlanCode
	Cycle       BillingCycle
	Months      int
	DeviceSeats int
	AmountIDR   int64
}

// QuoteBilling validates plan/cycle/extra seats and computes the authoritative IDR total
// using the default pricing catalog.
func QuoteBilling(planCode BillingPlanCode, cycle BillingCycle, extraSeats int) (BillingQuote, error) {
	return QuoteBillingWithPricing(DefaultBillingPricing(), planCode, cycle, extraSeats)
}

// QuoteBillingWithPricing validates plan/cycle/extra seats and computes the authoritative IDR total.
func QuoteBillingWithPricing(pricing BillingPricing, planCode BillingPlanCode, cycle BillingCycle, extraSeats int) (BillingQuote, error) {
	p := pricing.WithDefaults()
	if extraSeats < 0 || extraSeats > 50 {
		return BillingQuote{}, NewValidation("extraSeats out of range",
			FieldError{Field: "extraSeats", Message: "must be between 0 and 50"})
	}

	var months int
	switch cycle {
	case BillingCycleMonthly:
		months = 1
	case BillingCycleAnnual:
		months = 12
	default:
		return BillingQuote{}, NewValidation("invalid billing cycle",
			FieldError{Field: "cycle", Message: "must be monthly or annual"})
	}

	if planCode != BillingPlanStarter {
		return BillingQuote{}, NewValidation("invalid plan code",
			FieldError{Field: "planCode", Message: fmt.Sprintf("must be %s", BillingPlanStarter)})
	}

	amount := p.MonthlyTotal(extraSeats)
	if cycle == BillingCycleAnnual {
		amount *= int64(p.AnnualMonths)
	}
	return BillingQuote{
		PlanCode:    BillingPlanStarter,
		Cycle:       cycle,
		Months:      months,
		DeviceSeats: StarterBaseSeats + extraSeats,
		AmountIDR:   amount,
	}, nil
}

// QuoteSeatAddonWithPricing computes the marginal IDR charge to add addSeats terminals
// for the remaining duration of an active online license (never re-charging the base plan).
// DeviceSeats in the returned quote is the delta (addSeats) to add on payment.
func QuoteSeatAddonWithPricing(pricing BillingPricing, currentSeats, addSeats, remainingDays int) (BillingQuote, error) {
	p := pricing.WithDefaults()
	if addSeats < 1 || addSeats > 50 {
		return BillingQuote{}, NewValidation("extraSeats out of range",
			FieldError{Field: "extraSeats", Message: "must be between 1 and 50 for seat add-on"})
	}
	if remainingDays < 1 {
		return BillingQuote{}, NewValidation("license expired",
			FieldError{Field: "expiresAt", Message: "active unexpired license is required"})
	}
	remainingMonths := max(1, (remainingDays+30)/31)
	billableMonths := (remainingMonths/12)*p.AnnualMonths + min(remainingMonths%12, p.AnnualMonths)
	cycle := BillingCycleMonthly
	if remainingMonths >= 12 {
		cycle = BillingCycleAnnual
	}
	currentExtra := max(0, currentSeats-StarterBaseSeats)
	newExtra := currentExtra + addSeats
	monthlyDelta := p.MonthlyTotal(newExtra) - p.MonthlyTotal(currentExtra)
	return BillingQuote{
		PlanCode:    BillingPlanStarter,
		Cycle:       cycle,
		Months:      remainingMonths,
		DeviceSeats: addSeats,
		AmountIDR:   monthlyDelta * int64(billableMonths),
	}, nil
}
