package postgres

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"net/netip"
	"sort"
	"uuid"

	"tunaique-cloud/internal/adapter/postgres/dbgen"
	"tunaique-cloud/internal/domain"
	"tunaique-cloud/internal/repository"
)

type auditRepo struct {
	q *dbgen.Queries
}

var _ repository.AuditRepo = (*auditRepo)(nil)

// Create writes one audit entry. Failures are returned but callers may choose to ignore
// them: an audit write must never roll back a sale that already took money.
func (r *auditRepo) Create(ctx context.Context, e repository.AuditEntry) error {
	_, err := r.q.InsertAuditLog(ctx, dbgen.InsertAuditLogParams{
		StoreID:    uuidOrNil(deref(e.StoreID)),
		ActorID:    uuidOrNil(deref(e.ActorID)),
		Action:     e.Action,
		EntityType: e.EntityType,
		EntityID:   uuidOrNil(deref(e.EntityID)),
		BeforeData: nullableJSON(e.Before),
		AfterData:  nullableJSON(e.After),
		IpAddress:  ipOrNil(e.IPAddress),
		UserAgent:  e.UserAgent,
	})
	return toDBErr(err)
}

// List reads a tenant's trail newest first. The keyset cursor is (created_at, id) rather than an
// offset because an audit trail grows while it is being read: with offsets, page two can repeat
// an entry page one just returned.
func (r *auditRepo) List(
	ctx context.Context, storeID uuid.UUID, f repository.AuditFilter,
) ([]repository.AuditEntry, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := r.q.ListAuditLogs(ctx, dbgen.ListAuditLogsParams{
		StoreID:        toUUID(storeID),
		EntityType:     textOrNil(f.EntityType),
		EntityID:       uuidOrNilPtr(f.EntityID),
		ActorID:        uuidOrNilPtr(f.ActorID),
		Action:         textOrNil(f.Action),
		From:           dateOrNil(f.From),
		To:             dateOrNil(f.To),
		AfterCreatedAt: tsOrNil(f.AfterCreatedAt),
		AfterID:        int64OrNil(f.AfterID),
		Limit:          int32(limit),
	})
	if err != nil {
		return nil, toDBErr(err)
	}
	out := make([]repository.AuditEntry, 0, len(rows))
	for _, row := range rows {
		e := repository.AuditEntry{
			ID:         row.ID.Int64,
			StoreID:    uuidPtr(row.StoreID),
			ActorID:    uuidPtr(row.ActorID),
			Action:     row.Action,
			EntityType: row.EntityType,
			EntityID:   uuidPtr(row.EntityID),
			Before:     row.BeforeData,
			After:      row.AfterData,
		}
		if row.CreatedAt.Valid {
			e.CreatedAt = row.CreatedAt.Time.UTC()
		}
		out = append(out, e)
	}
	return out, nil
}

func nullableJSON(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	// Validate before storing: a diff that is not valid JSON would be unreadable later.
	if !jsontext.Value(b).IsValid() {
		return nil
	}
	return b
}

func ipOrNil(s *string) *netip.Addr {
	if s == nil || *s == "" {
		return nil
	}
	addr, err := netip.ParseAddr(*s)
	if err != nil {
		return nil
	}
	return &addr
}

type settingRepo struct {
	q *dbgen.Queries
}

var _ repository.SettingRepo = (*settingRepo)(nil)

func (r *settingRepo) loadDoc(ctx context.Context, storeID uuid.UUID) (map[string]map[string]json.RawMessage, error) {
	raw, err := r.q.GetStoreSettings(ctx, toUUID(storeID))
	if err != nil {
		return nil, toDBErr(err)
	}
	doc := make(map[string]map[string]json.RawMessage)
	if len(raw) == 0 {
		return doc, nil
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if doc == nil {
		doc = make(map[string]map[string]json.RawMessage)
	}
	return doc, nil
}

func (r *settingRepo) Upsert(ctx context.Context, storeID uuid.UUID, group, key string, value []byte) error {
	return toDBErr(r.q.UpsertStoreSettingKey(ctx, dbgen.UpsertStoreSettingKeyParams{
		ID:        toUUID(storeID),
		GroupName: group,
		Key:       key,
		Value:     value,
	}))
}

func (r *settingRepo) UpsertMany(ctx context.Context, storeID uuid.UUID, rows []repository.SettingRow) error {
	for _, row := range rows {
		if err := r.q.UpsertStoreSettingKey(ctx, dbgen.UpsertStoreSettingKeyParams{
			ID:        toUUID(storeID),
			GroupName: row.GroupName,
			Key:       row.Key,
			Value:     row.Value,
		}); err != nil {
			return toDBErr(err)
		}
	}
	return nil
}

func (r *settingRepo) Get(ctx context.Context, storeID uuid.UUID, group, key string) ([]byte, error) {
	doc, err := r.loadDoc(ctx, storeID)
	if err != nil {
		return nil, err
	}
	groupMap, ok := doc[group]
	if !ok {
		return nil, domain.ErrNotFound
	}
	val, ok := groupMap[key]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return []byte(val), nil
}

func (r *settingRepo) ListGroup(ctx context.Context, storeID uuid.UUID, group string) ([]repository.SettingRow, error) {
	doc, err := r.loadDoc(ctx, storeID)
	if err != nil {
		return nil, err
	}
	var groups []string
	if group == "" {
		groups = make([]string, 0, len(doc))
		for g := range doc {
			groups = append(groups, g)
		}
		sort.Strings(groups)
	} else if _, ok := doc[group]; ok {
		groups = []string{group}
	}
	var out []repository.SettingRow
	for _, g := range groups {
		keys := make([]string, 0, len(doc[g]))
		for k := range doc[g] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out = append(out, repository.SettingRow{
				StoreID:   storeID,
				GroupName: g,
				Key:       k,
				Value:     []byte(doc[g][k]),
			})
		}
	}
	return out, nil
}

type catalogRepo struct {
	q *dbgen.Queries
}

var _ repository.CatalogueRepo = (*catalogRepo)(nil)

func (r *catalogRepo) CreateCategory(ctx context.Context, storeID uuid.UUID, name, slug string) error {
	global, err := r.q.UpsertGlobalCategory(ctx, dbgen.UpsertGlobalCategoryParams{
		Name: name,
		Slug: slug,
	})
	if err != nil {
		return toDBErr(err)
	}
	_, err = r.q.AttachStoreCategory(ctx, dbgen.AttachStoreCategoryParams{
		StoreID:    toUUID(storeID),
		CategoryID: global.ID,
	})
	return toDBErr(err)
}

func (r *catalogRepo) GetCategoryBySlug(ctx context.Context, storeID uuid.UUID, slug string) (domain.Category, error) {
	row, err := r.q.GetCategoryBySlug(ctx, dbgen.GetCategoryBySlugParams{
		StoreID: toUUID(storeID),
		Slug:    slug,
	})
	if err != nil {
		return domain.Category{}, toDBErr(err)
	}
	return categoryFromRow(row.ID, row.StoreID, row.Name, row.Slug, row.IsActive, row.CreatedAt, row.UpdatedAt, row.DeletedAt, row.ServerSeq), nil
}

func (r *catalogRepo) CreateUnit(ctx context.Context, storeID uuid.UUID, name string) error {
	global, err := r.q.UpsertGlobalUnit(ctx, name)
	if err != nil {
		return toDBErr(err)
	}
	_, err = r.q.AttachStoreUnit(ctx, dbgen.AttachStoreUnitParams{
		StoreID: toUUID(storeID),
		UnitID:  global.ID,
	})
	return toDBErr(err)
}

func (r *catalogRepo) CreateExpenseCategory(ctx context.Context, storeID uuid.UUID, name, slug string) error {
	global, err := r.q.UpsertGlobalExpenseCategory(ctx, dbgen.UpsertGlobalExpenseCategoryParams{
		Name: name,
		Slug: slug,
	})
	if err != nil {
		return toDBErr(err)
	}
	_, err = r.q.AttachStoreExpenseCategory(ctx, dbgen.AttachStoreExpenseCategoryParams{
		StoreID:    toUUID(storeID),
		CategoryID: global.ID,
	})
	return toDBErr(err)
}
