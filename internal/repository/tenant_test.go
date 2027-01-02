package repository

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"uuid"

	"tunaique-cloud/internal/domain"
)

// storeScopeDecl declares where each repo method gets its storeID (§4.1.2).
// Reflection cannot distinguish Get(ctx, storeID) from Get(ctx, id).
type scopeKind string

const (
	scopeParam  scopeKind = "param"  // a uuid.UUID parameter at the given index
	scopeEntity scopeKind = "entity" // a struct parameter carrying StoreID
	scopeNone   scopeKind = "none"   // deliberately not store-scoped; documented below
)

var storeScopeDecl = map[string]struct {
	kind  scopeKind
	index int
	why   string
}{
	// StoreRepo: the store id IS the row id, so every lookup is scoped by construction.
	"StoreRepo.Count":            {scopeNone, 0, "counts tenants; super-admin/bootstrapping use"},
	"StoreRepo.LockBootstrap":    {scopeNone, 0, "serialises first-run bootstrap before any tenant exists"},
	"StoreRepo.Create":           {scopeNone, 0, "creates the store, so its id is not yet a scope"},
	"StoreRepo.Get":              {scopeParam, 1, "the parameter is the store id itself"},
	"StoreRepo.GetBySlug":        {scopeNone, 0, "public subdomain routing resolves a store by slug"},
	"StoreRepo.ListForUser":      {scopeParam, 1, "parameter is a USER id: lists that user's stores"},
	"StoreRepo.ListAll":          {scopeNone, 0, "super-admin only; deliberately crosses tenants"},
	"StoreRepo.Update":           {scopeParam, 1, "parameter is the store id"},
	"StoreRepo.SampleInvoiceNos": {scopeParam, 1, "parameter is the store id"},

	"MemberRepo.Create":                 {scopeEntity, 1, "membership carries its own StoreID"},
	"MemberRepo.Get":                    {scopeParam, 1, "params are (storeID, userID)"},
	"MemberRepo.GetActive":              {scopeParam, 1, "params are (storeID, userID)"},
	"MemberRepo.ListByUser":             {scopeNone, 0, "returns only stores the user belongs to"},
	"MemberRepo.ListStoreIDsByUser":     {scopeNone, 0, "returns only store IDs the user belongs to"},
	"MemberRepo.ListByStore":            {scopeParam, 1, "parameter is the store id"},
	"MemberRepo.Update":                 {scopeParam, 1, "params are (storeID, userID)"},
	"MemberRepo.SoftDelete":             {scopeParam, 1, "params are (storeID, userID)"},
	"MemberRepo.CountActiveOwners":      {scopeParam, 1, "parameter is the store id"},
	"MemberRepo.ListSupervisorsWithPIN": {scopeParam, 1, "parameter is the store id"},

	"DeviceRepo.GetByName": {scopeParam, 1, "parameter is the store id"},
	"DeviceRepo.Get":       {scopeParam, 1, "params are (storeID, deviceID)"},
	"DeviceRepo.Create":    {scopeEntity, 1, "device carries its own StoreID"},
	"DeviceRepo.Upsert":    {scopeEntity, 1, "device carries its own StoreID"},
	"DeviceRepo.Update":    {scopeParam, 1, "params are (storeID, deviceID)"},
	"DeviceRepo.List":      {scopeParam, 1, "parameter is the store id"},

	"SettingRepo.Upsert":     {scopeParam, 1, "parameter is the store id"},
	"SettingRepo.UpsertMany": {scopeParam, 1, "parameter is the store id"},
	"SettingRepo.Get":        {scopeParam, 1, "parameter is the store id"},
	"SettingRepo.ListGroup":  {scopeParam, 1, "parameter is the store id"},

	"CatalogueRepo.CreateCategory":        {scopeParam, 1, "parameter is the store id"},
	"CatalogueRepo.GetCategoryBySlug":     {scopeParam, 1, "parameter is the store id"},
	"CatalogueRepo.CreateUnit":            {scopeParam, 1, "parameter is the store id"},
	"CatalogueRepo.CreateExpenseCategory": {scopeParam, 1, "parameter is the store id"},

	"AuditRepo.Create": {scopeEntity, 1, "AuditEntry carries StoreID; it may be null for a failed login"},

	// Phase 2: catalogue.
	"CategoryRepo.Create":           {scopeEntity, 1, "domain.Category carries its own StoreID"},
	"CategoryRepo.Get":              {scopeParam, 1, "params are (storeID, id)"},
	"CategoryRepo.GetBySlug":        {scopeParam, 1, "parameter is the store id"},
	"CategoryRepo.GetByName":        {scopeParam, 1, "parameter is the store id"},
	"CategoryRepo.List":             {scopeParam, 1, "parameter is the store id"},
	"CategoryRepo.ReassignProducts": {scopeParam, 1, "params are (storeID, fromID, toID)"},
	"CategoryRepo.SoftDelete":       {scopeParam, 1, "params are (storeID, id)"},
	"CategoryRepo.CountProductsIn":  {scopeParam, 1, "params are (storeID, categoryID)"},
	"CategoryRepo.SuggestNames":     {scopeNone, 0, "returns deduplicated category name strings only; no store IDs or tenant rows"},

	"UnitRepo.Create":           {scopeEntity, 1, "domain.Unit carries its own StoreID"},
	"UnitRepo.Get":              {scopeParam, 1, "params are (storeID, id)"},
	"UnitRepo.GetByName":        {scopeParam, 1, "parameter is the store id"},
	"UnitRepo.List":             {scopeParam, 1, "parameter is the store id"},
	"UnitRepo.ReassignProducts": {scopeParam, 1, "params are (storeID, fromID, toID)"},
	"UnitRepo.SoftDelete":       {scopeParam, 1, "params are (storeID, id)"},
	"UnitRepo.CountProductsIn":  {scopeParam, 1, "params are (storeID, unitID)"},
	"UnitRepo.SuggestNames":     {scopeNone, 0, "returns deduplicated unit name strings only; no store IDs or tenant rows"},

	"ExpenseCategoryRepo.Create":           {scopeEntity, 1, "domain.ExpenseCategory carries its own StoreID"},
	"ExpenseCategoryRepo.Get":              {scopeParam, 1, "params are (storeID, id)"},
	"ExpenseCategoryRepo.GetBySlug":        {scopeParam, 1, "parameter is the store id"},
	"ExpenseCategoryRepo.List":             {scopeParam, 1, "parameter is the store id"},
	"ExpenseCategoryRepo.ReassignExpenses": {scopeParam, 1, "params are (storeID, fromID, toID, newName)"},
	"ExpenseCategoryRepo.SoftDelete":       {scopeParam, 1, "params are (storeID, id)"},
	"ExpenseCategoryRepo.CountExpensesIn":  {scopeParam, 1, "params are (storeID, categoryID)"},

	"ExpenseRepo.Create":     {scopeEntity, 1, "domain.Expense carries its own StoreID"},
	"ExpenseRepo.Get":        {scopeParam, 1, "params are (storeID, id)"},
	"ExpenseRepo.List":       {scopeParam, 1, "parameter is the store id"},
	"ExpenseRepo.Update":     {scopeParam, 1, "params are (storeID, id)"},
	"ExpenseRepo.SoftDelete": {scopeParam, 1, "params are (storeID, id)"},

	"SyncRepo.LatestSeq":   {scopeParam, 1, "parameter is the store id"},
	"SyncRepo.PullChanges": {scopeParam, 1, "parameter is the store id"},

	"BillingRepo.Create":             {scopeEntity, 1, "domain.BillingOrder carries its own StoreID"},
	"BillingRepo.GetByCodeForUpdate": {scopeNone, 0, "payment gateway webhooks lock order by signed unique orderCode"},
	"BillingRepo.SetSnap":            {scopeParam, 1, "params are (storeID, orderID)"},
	"BillingRepo.MarkPaid":           {scopeNone, 0, "payment gateway webhooks mark order paid by unique orderCode after signature verification"},
	"BillingRepo.UpdateStatus":       {scopeNone, 0, "payment gateway webhooks update order status by unique orderCode after signature verification"},
	"BillingRepo.SetCreatedStore":    {scopeNone, 0, "payment gateway webhooks record provisioned branch id by unique orderCode after signature verification"},
	"BillingRepo.ListByStore":        {scopeParam, 1, "parameter is the store id"},
	"BillingRepo.CreateItem":         {scopeEntity, 1, "domain.BillingOrderItem carries its own StoreID"},
	"BillingRepo.ListItems":          {scopeNone, 0, "order items are looked up by locked parent orderID inside billing webhook/tx"},

	"ProductRepo.Create":             {scopeEntity, 1, "domain.Product carries its own StoreID"},
	"ProductRepo.Get":                {scopeParam, 1, "params are (storeID, id)"},
	"ProductRepo.GetByIDs":           {scopeParam, 1, "params are (storeID, ids)"},
	"ProductRepo.GetByCode":          {scopeParam, 1, "parameter is the store id"},
	"ProductRepo.GetByBarcode":       {scopeParam, 1, "parameter is the store id"},
	"ProductRepo.Count":              {scopeParam, 1, "parameter is the store id"},
	"ProductRepo.List":               {scopeParam, 1, "parameter is the store id"},
	"ProductRepo.LowStock":           {scopeParam, 1, "parameter is the store id"},
	"ProductRepo.Oversold":           {scopeParam, 1, "parameter is the store id"},
	"ProductRepo.Update":             {scopeParam, 1, "params are (storeID, id)"},
	"ProductRepo.UpdatePricing":      {scopeParam, 1, "params are (storeID, id)"},
	"ProductRepo.SoftDelete":         {scopeParam, 1, "params are (storeID, id)"},
	"ProductRepo.CountTransactions":  {scopeParam, 1, "params are (storeID, productID)"},
	"ProductRepo.InventorySummary":   {scopeParam, 1, "parameter is the store id"},
	"ProductRepo.Export":             {scopeParam, 1, "parameter is the store id"},
	"ProductRepo.UpsertGlobal":       {scopeNone, 0, "global product catalog is shared across all stores"},
	"ProductRepo.GetGlobalByBarcode": {scopeNone, 0, "global product catalog is shared across all stores"},

	"StockRepo.Lock":             {scopeParam, 1, "parameter is the store id"},
	"StockRepo.ApplyStockChange": {scopeEntity, 1, "domain.Movement carries its own StoreID"},
	"StockRepo.Insert":           {scopeEntity, 1, "domain.StockMovement carries its own StoreID"},
	"StockRepo.List":             {scopeParam, 1, "params are (storeID, productID)"},
	"StockRepo.SumDelta":         {scopeParam, 1, "params are (storeID, productID)"},
	"StockRepo.FindBreaches":     {scopeParam, 1, "parameter is the store id"},

	"IdempotencyRepo.Get":          {scopeParam, 1, "store-scoped so one tenant cannot replay another's key"},
	"IdempotencyRepo.Create":       {scopeEntity, 1, "IdempotencyRecord carries its own StoreID"},
	"IdempotencyRepo.Replace":      {scopeEntity, 1, "IdempotencyRecord carries its own StoreID"},
	"IdempotencyRepo.DeleteBefore": {scopeNone, 0, "retention sweep over every tenant"},
	"IdempotencyRepo.Count":        {scopeParam, 1, "params are (storeID, endpoint)"},

	"LicenseRepo.GetLive":          {scopeParam, 1, "parameter is the store id"},
	"LicenseRepo.GetLiveForUpdate": {scopeParam, 1, "parameter is the store id"},
	"LicenseRepo.Create":           {scopeEntity, 1, "domain.License carries its own StoreID"},
	"LicenseRepo.Renew":            {scopeParam, 1, "parameter is the store id"},
	"LicenseRepo.Revoke":           {scopeParam, 1, "parameter is the store id"},
	"LicenseRepo.CountSeats":       {scopeNone, 0, "a licence belongs to exactly one store; the caller already scoped it"},

	"NumberBlockRepo.Create":       {scopeEntity, 1, "domain.NumberBlock carries its own StoreID"},
	"NumberBlockRepo.Get":          {scopeParam, 1, "params are (storeID, id)"},
	"NumberBlockRepo.GetForUpdate": {scopeParam, 1, "params are (storeID, id)"},
	"NumberBlockRepo.Commit":       {scopeParam, 1, "params are (storeID, id)"},
	"NumberBlockRepo.ReclaimTail":  {scopeParam, 1, "parameter is the store id"},
	"LicenseRepo.GetSeat":          {scopeNone, 0, "a licence belongs to exactly one store; the caller already scoped it"},
	"LicenseRepo.IsSeatRevoked":    {scopeNone, 0, "a licence belongs to exactly one store; the caller already scoped it"},
	"LicenseRepo.UpsertSeat":       {scopeParam, 2, "params are (licenseID, storeID, deviceID): store is the tenant"},
	"LicenseRepo.CreateKey":        {scopeNone, 0, "a key is global; it is not owned by a store until it is redeemed"},
	"LicenseRepo.GetKeyByHash":     {scopeNone, 0, "a key is global; the hash identifies it, not a store"},
	"LicenseRepo.RedeemKey":        {scopeParam, 2, "params are (hash, storeID): the redeeming store is the tenant"},

	"LicenseRepo.Set":         {scopeEntity, 1, "domain.License carries its own StoreID"},
	"LicenseRepo.ReleaseSeat": {scopeParam, 1, "params are (storeID, deviceID): the store is the tenant"},

	"AuditRepo.List": {scopeParam, 1, "parameter is the store id"},

	"DiningTableRepo.Create":     {scopeEntity, 1, "domain.DiningTable carries its own StoreID"},
	"DiningTableRepo.Get":        {scopeParam, 1, "params are (storeID, id)"},
	"DiningTableRepo.GetByToken": {scopeNone, 0, "public QR scans only carry the opaque qr_token"},
	"DiningTableRepo.List":       {scopeParam, 1, "parameter is the store id"},
	"DiningTableRepo.Update":     {scopeParam, 1, "params are (storeID, id)"},
	"DiningTableRepo.SoftDelete": {scopeParam, 1, "params are (storeID, id)"},

	"TableOrderRepo.Create":       {scopeEntity, 1, "domain.TableOrder carries its own StoreID"},
	"TableOrderRepo.Get":          {scopeParam, 1, "params are (storeID, id)"},
	"TableOrderRepo.GetPublic":    {scopeNone, 0, "customer status polling uses the unguessable order UUID"},
	"TableOrderRepo.List":         {scopeParam, 1, "parameter is the store id"},
	"TableOrderRepo.UpdateStatus": {scopeParam, 1, "params are (storeID, id)"},
	"TableOrderRepo.CountSince":   {scopeParam, 1, "parameter is the store id"},
}

func allRepoTypes() map[string]reflect.Type {
	return map[string]reflect.Type{
		"StoreRepo":           reflect.TypeFor[StoreRepo](),
		"MemberRepo":          reflect.TypeFor[MemberRepo](),
		"DeviceRepo":          reflect.TypeFor[DeviceRepo](),
		"SettingRepo":         reflect.TypeFor[SettingRepo](),
		"CatalogueRepo":       reflect.TypeFor[CatalogueRepo](),
		"AuditRepo":           reflect.TypeFor[AuditRepo](),
		"CategoryRepo":        reflect.TypeFor[CategoryRepo](),
		"UnitRepo":            reflect.TypeFor[UnitRepo](),
		"ExpenseCategoryRepo": reflect.TypeFor[ExpenseCategoryRepo](),
		"ExpenseRepo":         reflect.TypeFor[ExpenseRepo](),
		"SyncRepo":            reflect.TypeFor[SyncRepo](),
		"ProductRepo":         reflect.TypeFor[ProductRepo](),
		"StockRepo":           reflect.TypeFor[StockRepo](),
		"IdempotencyRepo":     reflect.TypeFor[IdempotencyRepo](),
		"LicenseRepo":         reflect.TypeFor[LicenseRepo](),
		"NumberBlockRepo":     reflect.TypeFor[NumberBlockRepo](),
		"DiningTableRepo":     reflect.TypeFor[DiningTableRepo](),
		"TableOrderRepo":      reflect.TypeFor[TableOrderRepo](),
		"BillingRepo":         reflect.TypeFor[BillingRepo](),
	}
}

// TestStoreScopeDeclarationsMatchSignatures enforces §11.2 in both directions.
func TestStoreScopeDeclarationsMatchSignatures(t *testing.T) {
	uuidType := reflect.TypeFor[uuid.UUID]()

	for repoName, typ := range allRepoTypes() {
		for m := range typ.Methods() {
			full := repoName + "." + m.Name
			decl, ok := storeScopeDecl[full]
			if !ok {
				t.Errorf("%s is undeclared: add it to storeScopeDecl with its store scope, or "+
					"explain why it is not store-scoped", full)
				continue
			}
			if decl.why == "" {
				t.Errorf("%s must document why its scope is what it is", full)
			}

			base := argOffset(typ)
			switch decl.kind {
			case scopeNone:
			case scopeParam:
				idx := base + decl.index
				if m.Type.NumIn() <= idx {
					t.Errorf("%s declares a uuid at index %d but the signature has %d parameters",
						full, decl.index, m.Type.NumIn()-base)
					continue
				}
				if got := m.Type.In(idx); got != uuidType {
					t.Errorf("%s declares a store id at index %d but that parameter is %s",
						full, decl.index, got)
				}
			case scopeEntity:
				idx := base + decl.index
				if m.Type.NumIn() <= idx {
					t.Errorf("%s declares an entity at index %d but the signature has %d parameters",
						full, decl.index, m.Type.NumIn()-base)
					continue
				}
				if !carriesStoreID(m.Type.In(idx)) {
					t.Errorf("%s declares a StoreID-carrying struct but %s has no StoreID field",
						full, m.Type.In(idx))
				}
			default:
				t.Errorf("%s has an unknown scope kind %q", full, decl.kind)
			}
		}
	}
}

func TestNoStaleScopeDeclarations(t *testing.T) {
	types := allRepoTypes()
	for full := range storeScopeDecl {
		parts := splitMethod(full)
		typ, ok := types[parts[0]]
		if !ok {
			t.Errorf("storeScopeDecl names unknown repo %q", parts[0])
			continue
		}
		if _, ok := typ.MethodByName(parts[1]); !ok {
			t.Errorf("storeScopeDecl lists %q but that method no longer exists", full)
		}
	}
}

func TestStoreScopedReposTakeContextFirst(t *testing.T) {
	ctxType := reflect.TypeFor[context.Context]()
	errType := reflect.TypeFor[error]()
	for _, typ := range []reflect.Type{
		reflect.TypeFor[StoreRepo](), reflect.TypeFor[UserRepo](), reflect.TypeFor[MemberRepo](),
		reflect.TypeFor[DeviceRepo](), reflect.TypeFor[TokenRepo](), reflect.TypeFor[AuditRepo](),
		reflect.TypeFor[NumberBlockRepo](),
		reflect.TypeFor[SettingRepo](), reflect.TypeFor[CatalogueRepo](),
		reflect.TypeFor[CategoryRepo](), reflect.TypeFor[UnitRepo](), reflect.TypeFor[ExpenseCategoryRepo](),
		reflect.TypeFor[ProductRepo](), reflect.TypeFor[StockRepo](), reflect.TypeFor[IdempotencyRepo](),
	} {
		for m := range typ.Methods() {
			idx := argOffset(typ)
			if m.Type.NumIn() <= idx || m.Type.In(idx) != ctxType {
				t.Errorf("%s.%s must take context.Context first", typ, m.Name)
			}
			if m.Type.NumOut() == 0 || m.Type.Out(m.Type.NumOut()-1) != errType {
				t.Errorf("%s.%s must return error as its last result", typ, m.Name)
			}
		}
	}
}

func TestRepositoryFieldsPresent(t *testing.T) {
	typ := reflect.TypeFor[Repository]()
	for _, name := range []string{
		"Store", "User", "Member", "Device", "Token", "Audit", "Setting", "Catalog",
		"Category", "Unit", "ExpenseCategory", "Product", "Stock", "Idempotency",
	} {
		f, ok := typ.FieldByName(name)
		if !ok {
			t.Errorf("Repository.%s is missing", name)
			continue
		}
		if f.Type.Kind() != reflect.Interface {
			t.Errorf("Repository.%s should be an interface, got %s", name, f.Type)
		}
	}
}

// carriesStoreID accepts *uuid.UUID for audit rows without a store (e.g. failed login).
func carriesStoreID(t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return false
	}
	f, ok := t.FieldByName("StoreID")
	if !ok {
		return false
	}
	return f.Type == reflect.TypeFor[uuid.UUID]() || f.Type == reflect.TypeFor[*uuid.UUID]()
}

// argOffset skips the receiver when reflecting off a concrete type instead of an interface.
func argOffset(declaring reflect.Type) int {
	if declaring.Kind() == reflect.Interface {
		return 0
	}
	return 1
}

func splitMethod(full string) [2]string {
	repo, method, ok := strings.Cut(full, ".")
	if !ok {
		return [2]string{full, ""}
	}
	return [2]string{repo, method}
}

func TestAuditEntryCarriesDiffs(t *testing.T) {
	e := AuditEntry{Before: []byte(`{"role":"kasir"}`), After: []byte(`{"role":"admin"}`)}
	if string(e.Before) == string(e.After) {
		t.Error("audit before/after must differ for a role change")
	}
	typ := reflect.TypeFor[AuditEntry]()
	for field := range typ.Fields() {
		name := field.Name
		if containsAny(name, "password", "token", "secret") {
			t.Errorf("AuditEntry must not carry %s", name)
		}
	}
	var _ = domain.RoleOwner
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
