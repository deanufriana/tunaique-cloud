package domain

import (
	"time"
	"uuid"
)

// LicenseSeat is one terminal's hold on a licence.
//
// The seat is the licence's unit of account, not the user: a till with three cashiers
// working it is still one till, because the thing that needs a licence is the machine, not
// the person standing in front of it.
type LicenseSeat struct {
	ID          int64
	LicenseID   uuid.UUID
	StoreID     uuid.UUID
	DeviceID    uuid.UUID
	FirstSeenAt time.Time
	LastSeenAt  time.Time
	// RevokedAt frees the seat without deleting the record of what that terminal sold. The
	// audit trail of a licence is worth more than the seat.
	RevokedAt *time.Time
}
