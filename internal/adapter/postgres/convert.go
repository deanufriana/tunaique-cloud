package postgres

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"tunaique-cloud/internal/adapter/postgres/dbgen"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/pkg/money"
)

// toDBErr translates driver errors into domain sentinels. This is the ONLY place that
// knows about pgconn error codes (PRD §4.1: repositories reject on integrity
// violations, they do not contain business rules).
func toDBErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	}
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		switch pgErr.Code {
		case "23505": // unique_violation
			return &domain.DuplicateError{
				Field:   constraintField(pgErr.ConstraintName),
				Value:   "",
				Message: fmt.Sprintf("duplicate value for %s", pgErr.ConstraintName),
			}
		case "23503": // foreign_key_violation
			return domain.ErrNotFound
		case "23514": // check_violation
			return domain.NewValidation("check constraint violated",
				domain.FieldError{Field: constraintField(pgErr.ConstraintName), Message: pgErr.ConstraintName})
		case "40001", "40P01": // serialisation failure / deadlock: retryable, see db.RetryTx
			return err
		}
	}
	return err
}

// constraintField turns a Postgres constraint name into the API's field name.
func constraintField(name string) string {
	if name == "" {
		return ""
	}
	if s, ok := strings.CutSuffix(name, "_key"); ok {
		return s
	}
	if s, ok := strings.CutSuffix(name, "_idx"); ok {
		return s
	}
	return name
}

func toUUID(u uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: u, Valid: true}
}

// uuidOrNil maps a zero uuid to SQL NULL.
func uuidOrNil(u uuid.UUID) pgtype.UUID {
	if u == uuid.Nil() {
		return pgtype.UUID{}
	}
	return toUUID(u)
}

func mustUUID(p pgtype.UUID) uuid.UUID {
	if !p.Valid {
		return uuid.Nil()
	}
	return uuid.UUID(p.Bytes)
}

func uuidPtr(p pgtype.UUID) *uuid.UUID {
	if !p.Valid {
		return nil
	}
	return new(uuid.UUID(p.Bytes))
}

func uuidOrNilPtr(u *uuid.UUID) pgtype.UUID {
	if u == nil {
		return pgtype.UUID{}
	}
	return toUUID(*u)
}

func textOrNil(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func boolOrNil(b *bool) pgtype.Bool {
	if b == nil {
		return pgtype.Bool{}
	}
	return pgtype.Bool{Bool: *b, Valid: true}
}

// int32OrNil maps an optional int64 onto a SQL integer, which is what every count and width
// column in this schema uses.
func int4OrNil(v *int32) pgtype.Int4 {
	if v == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: *v, Valid: true}
}

func fromInt4(v pgtype.Int4) *int32 {
	if !v.Valid {
		return nil
	}
	return new(v.Int32)
}

func int32OrNil(v *int64) pgtype.Int4 {
	if v == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(*v), Valid: true}
}

func intOrNil(v *int) pgtype.Int4 {
	if v == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(*v), Valid: true}
}

func int64OrNil(v *int64) pgtype.Int8 {
	if v == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *v, Valid: true}
}

var int64ToInt4 = int32OrNil

// textOf reads a nullable column into the plain string the domain uses.
func textOf(t pgtype.Text) string {
	if !t.Valid {
		return ""
	}
	return t.String
}

func roleOrNil(r *domain.Role) pgtype.Text {
	if r == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: string(*r), Valid: true}
}

func toTimestamptz(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func tsOrNil(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return toTimestamptz(*t)
}

func tsPtr(p pgtype.Timestamptz) *time.Time {
	if !p.Valid {
		return nil
	}
	return new(p.Time.UTC())
}

// numericToBP converts stores.tax_rate (numeric(5,4)) into basis points without ever
// touching a float. Postgres renders numeric as exact text, and money.ParseRateBP is the
// single tested parser for it.
//
// An unparseable rate yields 0 rather than an error on the read paths, because a tax rate
// that somehow failed to parse must not take down a whole list response. storeFrom is the
// one caller that surfaces the error, and it calls numericToBPErr.
func numericToBP(n pgtype.Numeric) int64 {
	bp, _ := numericToBPErr(n)
	return bp
}

// numericToBPErr is numericToBP for the single caller that must not swallow a bad rate.
func numericToBPErr(n pgtype.Numeric) (int64, error) {
	if !n.Valid || n.NaN || n.Int == nil {
		return 0, nil
	}
	v, err := n.Value()
	if err != nil {
		return 0, fmt.Errorf("read tax rate: %w", err)
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	if i := strings.IndexByte(s, '.'); i >= 0 {
		// Trim redundant trailing zeros so an unconstrained numeric rendering such as
		// "0.11000000000000000000" still parses as 4 decimals.
		s = strings.TrimRight(s, "0")
		if strings.HasSuffix(s, ".") {
			s += "0"
		}
	}
	return money.ParseRateBP(s)
}

func storeFrom(r dbgenStore) (domain.Store, error) {
	bp, err := numericToBPErr(r.TaxRate)
	if err != nil {
		return domain.Store{}, err
	}
	return domain.Store{
		ID:                 mustUUID(r.ID),
		Name:               r.Name,
		Address:            r.Address,
		Phone:              r.Phone,
		Whatsapp:           r.Whatsapp,
		NPWP:               r.Npwp,
		City:               textOf(r.City),
		Province:           textOf(r.Province),
		RegistrationSource: r.RegistrationSource,
		LogoURL:            r.LogoUrl,
		Timezone:           r.Timezone,
		Slug:               textOf(r.Slug),
		Currency:           r.Currency,
		TaxRateBP:          bp,
		PriceRounding:      int64(r.PriceRounding),
		InvoiceFormat:      r.InvoiceFormat,
		InvoiceSeqWidth:    int(r.InvoiceSeqWidth),
		IsActive:           r.IsActive,
		CreatedAt:          r.CreatedAt.Time.UTC(),
		UpdatedAt:          r.UpdatedAt.Time.UTC(),
	}, nil
}

func userFrom(r dbgenUser) domain.User {
	return domain.User{
		ID:              mustUUID(r.ID),
		Username:        r.Username,
		Email:           r.Email,
		FullName:        r.FullName,
		PasswordHash:    r.PasswordHash,
		GoogleSub:       r.GoogleSub.String,
		Phone:           r.Phone,
		AvatarURL:       r.AvatarUrl,
		IsSuperAdmin:    r.IsSuperAdmin,
		Status:          r.Status,
		EmailVerifiedAt: tsPtr(r.EmailVerifiedAt),
		LastLoginAt:     tsPtr(r.LastLoginAt),
		CreatedAt:       r.CreatedAt.Time.UTC(),
		UpdatedAt:       r.UpdatedAt.Time.UTC(),
	}
}

func memberFrom(r dbgenMember) domain.StoreMember {
	return domain.StoreMember{
		ID:        mustUUID(r.ID),
		StoreID:   mustUUID(r.StoreID),
		UserID:    mustUUID(r.UserID),
		Role:      domain.Role(r.Role),
		Status:    r.Status,
		CreatedAt: r.CreatedAt.Time.UTC(),
		UpdatedAt: r.UpdatedAt.Time.UTC(),
	}
}

func deviceFrom(r dbgenDevice) domain.Device {
	return domain.Device{
		ID:            mustUUID(r.ID),
		StoreID:       mustUUID(r.StoreID),
		Name:          r.Name,
		Platform:      r.Platform,
		AppVersion:    r.AppVersion,
		LastSyncAt:    tsPtr(r.LastSyncAt),
		SyncBlocked:   r.SyncBlocked,
		BlockedReason: r.BlockedReason,
		CreatedAt:     r.CreatedAt.Time.UTC(),
		UpdatedAt:     r.UpdatedAt.Time.UTC(),
	}
}

func categoryFromRow(
	id int32,
	storeID pgtype.UUID,
	name, slug string,
	isActive bool,
	createdAt, updatedAt, deletedAt pgtype.Timestamptz,
	serverSeq int64,
) domain.Category {
	return domain.Category{
		ID:        id,
		StoreID:   mustUUID(storeID),
		Name:      name,
		Slug:      slug,
		IsActive:  isActive,
		ServerSeq: serverSeq,
		CreatedAt: createdAt.Time.UTC(),
		UpdatedAt: updatedAt.Time.UTC(),
		DeletedAt: tsPtr(deletedAt),
	}
}

func unitFromRow(
	id int32,
	storeID pgtype.UUID,
	name string,
	createdAt, updatedAt, deletedAt pgtype.Timestamptz,
	serverSeq int64,
) domain.Unit {
	return domain.Unit{
		ID:        id,
		StoreID:   mustUUID(storeID),
		Name:      name,
		ServerSeq: serverSeq,
		CreatedAt: createdAt.Time.UTC(),
		UpdatedAt: updatedAt.Time.UTC(),
		DeletedAt: tsPtr(deletedAt),
	}
}

func expenseCategoryFromRow(
	id int32,
	storeID pgtype.UUID,
	name, slug string,
	isActive bool,
	createdAt, updatedAt, deletedAt pgtype.Timestamptz,
	serverSeq int64,
) domain.ExpenseCategory {
	return domain.ExpenseCategory{
		ID:        id,
		StoreID:   mustUUID(storeID),
		Name:      name,
		Slug:      slug,
		IsActive:  isActive,
		ServerSeq: serverSeq,
		CreatedAt: createdAt.Time.UTC(),
		UpdatedAt: updatedAt.Time.UTC(),
		DeletedAt: tsPtr(deletedAt),
	}
}

// uuidSlice maps a slice of ids to the pgtype form sqlc generates for `ANY($1::uuid[])`.
func uuidSlice(ids []uuid.UUID) []pgtype.UUID {
	out := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		out = append(out, toUUID(id))
	}
	return out
}

// dateOrNil maps an optional time to a SQL date.
func dateOrNil(t *time.Time) pgtype.Date {
	if t == nil {
		return pgtype.Date{}
	}
	return toDate(*t)
}

// toDate truncates to the calendar date the caller already resolved, in whatever location it
// carries. Do NOT call t.UTC() first: the caller has already converted the instant into the
// store's timezone (or parsed a plain YYYY-MM-DD, which is UTC midnight), and converting to
// UTC shifts the day back for every positive-offset store (README: business_date is the
// store's calendar). pgtype.Date keeps only Y/M/D, so the wall-clock date is what we want.
func toDate(t time.Time) pgtype.Date {
	y, m, d := t.Date()
	return pgtype.Date{Time: time.Date(y, m, d, 0, 0, 0, 0, time.UTC), Valid: true}
}

// pgDate parses a YYYY-MM-DD string, used for report filters that arrive as text.
func pgDate(s string) pgtype.Date {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return pgtype.Date{}
	}
	return toDate(t)
}

// auditJSON renders the fields worth keeping in an audit row. Deliberately narrow: §5.4 says
// diffs, never full row snapshots, and a password or token must never appear.
func auditJSON(txn domain.Transaction, invoice string) []byte {
	payload := map[string]any{
		"invoiceNo":      firstNonEmpty(invoice, txn.InvoiceNo),
		"total":          txn.Total,
		"paidAmount":     txn.PaidAmount,
		"changeAmount":   txn.ChangeAmount,
		"discountAmount": txn.DiscountAmount,
		"taxAmount":      txn.TaxAmount,
		"paymentMethod":  txn.PaymentMethod,
		"status":         txn.Status,
		"businessDate":   txn.BusinessDate.Format(time.DateOnly),
	}
	if len(txn.Items) > 0 {
		items := make([]map[string]any, 0, len(txn.Items))
		for _, it := range txn.Items {
			items = append(items, map[string]any{
				"productCode": it.ProductCode, "qty": it.Qty, "lineTotal": it.LineTotal,
			})
		}
		payload["items"] = items
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	return b
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func transactionFrom(row dbgen.Transaction) domain.Transaction {
	return domain.Transaction{
		ID:               mustUUID(row.ID),
		StoreID:          mustUUID(row.StoreID),
		InvoiceNo:        row.InvoiceNo,
		CustomerID:       uuidPtr(row.CustomerID),
		CustomerName:     row.CustomerName,
		CashierID:        mustUUID(row.CashierID),
		CashierName:      row.CashierName,
		DeviceID:         uuidPtr(row.DeviceID),
		Subtotal:         row.Subtotal,
		DiscountType:     row.DiscountType,
		DiscountValue:    row.DiscountValue,
		DiscountAmount:   row.DiscountAmount,
		TaxRateBP:        numericToBP(row.TaxRate),
		TaxAmount:        row.TaxAmount,
		RoundingDiscount: row.RoundingDiscount,
		Total:            row.Total,
		PaidAmount:       row.PaidAmount,
		ChangeAmount:     row.ChangeAmount,
		PaymentMethod:    row.PaymentMethod,
		Status:           row.Status,
		Note:             row.Note,
		BusinessDate:     row.BusinessDate.Time.UTC(),
		ClientCreatedAt:  tsPtr(row.ClientCreatedAt),
		CreatedAt:        row.CreatedAt.Time.UTC(),
		ServerSeq:        row.ServerSeq,
		IsSyncedOffline:  row.IsSyncedOffline,
		SyncWarning:      row.SyncWarning,
		ItemsSold:        int64(row.ItemsSold),
	}
}

func transactionItemFrom(row dbgen.TransactionItem) domain.TransactionItem {
	return domain.TransactionItem{
		ID:            mustUUID(row.ID),
		StoreID:       mustUUID(row.StoreID),
		TransactionID: mustUUID(row.TransactionID),
		ProductID:     uuidPtr(row.ProductID),
		ProductCode:   row.ProductCode,
		ProductName:   row.ProductName,
		Price:         row.Price,
		BuyPrice:      row.BuyPrice,
		Qty:           int(row.Qty),
		LineTotal:     row.LineTotal,
		RefundedQty:   int(row.RefundedQty),
		CreatedAt:     row.CreatedAt.Time.UTC(),
	}
}
