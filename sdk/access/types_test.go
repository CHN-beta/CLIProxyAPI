package access

import (
	"math"
	"testing"
)

func f64(v float64) *float64 { return &v }

func TestResolveBillingPolicy(t *testing.T) {
	tests := []struct {
		name    string
		entry   APIKeyEntry
		want    BillingPolicy
		wantErr bool
	}{
		{
			name:  "all omitted defaults to unlimited",
			entry: APIKeyEntry{Key: "k"},
			want:  BillingPolicy{Mode: BillingModeUnlimited},
		},
		{
			name:  "explicit unlimited",
			entry: APIKeyEntry{Key: "k", BillingMode: BillingModeUnlimited},
			want:  BillingPolicy{Mode: BillingModeUnlimited},
		},
		{
			name:  "explicit postpaid",
			entry: APIKeyEntry{Key: "k", BillingMode: BillingModePostpaid, MonthlyCreditLimit: f64(500)},
			want:  BillingPolicy{Mode: BillingModePostpaid, MonthlyCreditLimit: 500},
		},
		{
			name:  "inferred postpaid from monthly-credit-limit",
			entry: APIKeyEntry{Key: "k", MonthlyCreditLimit: f64(100)},
			want:  BillingPolicy{Mode: BillingModePostpaid, MonthlyCreditLimit: 100},
		},
		{
			name:  "explicit prepaid default overdraft 0",
			entry: APIKeyEntry{Key: "k", BillingMode: BillingModePrepaid},
			want:  BillingPolicy{Mode: BillingModePrepaid, OverdraftLimit: 0},
		},
		{
			name:  "explicit prepaid with overdraft",
			entry: APIKeyEntry{Key: "k", BillingMode: BillingModePrepaid, OverdraftLimit: f64(10)},
			want:  BillingPolicy{Mode: BillingModePrepaid, OverdraftLimit: 10},
		},
		{
			name:  "inferred prepaid from overdraft-limit",
			entry: APIKeyEntry{Key: "k", OverdraftLimit: f64(5)},
			want:  BillingPolicy{Mode: BillingModePrepaid, OverdraftLimit: 5},
		},
		{
			name:    "postpaid missing monthly-credit-limit",
			entry:   APIKeyEntry{Key: "k", BillingMode: BillingModePostpaid},
			wantErr: true,
		},
		{
			name:    "postpaid zero monthly-credit-limit",
			entry:   APIKeyEntry{Key: "k", BillingMode: BillingModePostpaid, MonthlyCreditLimit: f64(0)},
			wantErr: true,
		},
		{
			name:    "postpaid with overdraft-limit forbidden",
			entry:   APIKeyEntry{Key: "k", BillingMode: BillingModePostpaid, MonthlyCreditLimit: f64(100), OverdraftLimit: f64(10)},
			wantErr: true,
		},
		{
			name:    "prepaid with negative overdraft-limit forbidden",
			entry:   APIKeyEntry{Key: "k", BillingMode: BillingModePrepaid, OverdraftLimit: f64(-1)},
			wantErr: true,
		},
		{
			name:    "prepaid with monthly-credit-limit forbidden",
			entry:   APIKeyEntry{Key: "k", BillingMode: BillingModePrepaid, MonthlyCreditLimit: f64(100)},
			wantErr: true,
		},
		{
			name:    "unlimited with monthly-credit-limit forbidden",
			entry:   APIKeyEntry{Key: "k", BillingMode: BillingModeUnlimited, MonthlyCreditLimit: f64(100)},
			wantErr: true,
		},
		{
			name:    "both limits without mode forbidden",
			entry:   APIKeyEntry{Key: "k", MonthlyCreditLimit: f64(100), OverdraftLimit: f64(10)},
			wantErr: true,
		},
		{
			name:    "unknown billing mode",
			entry:   APIKeyEntry{Key: "k", BillingMode: "hybrid"},
			wantErr: true,
		},
		{
			name:    "NaN limit rejected",
			entry:   APIKeyEntry{Key: "k", BillingMode: BillingModePostpaid, MonthlyCreditLimit: f64(math.NaN())},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.entry.ResolveBillingPolicy()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got policy %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("policy = %+v, want %+v", got, tc.want)
			}
		})
	}
}
