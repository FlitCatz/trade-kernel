package broker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/shopspring/decimal"
)

type costProfileFileDTO struct {
	EffectiveFrom string         `json:"effective_from"`
	KRX           krxCostFileDTO `json:"KRX"`
	US            usCostFileDTO  `json:"US"`
}

type krxCostFileDTO struct {
	Currency      string            `json:"currency"`
	Rounding      string            `json:"rounding"`
	BrokerFeeRate string            `json:"broker_fee_rate"`
	SellTaxRates  map[string]string `json:"sell_tax_rates"`
}

type usCostFileDTO struct {
	Currency         string `json:"currency"`
	Rounding         string `json:"rounding"`
	BrokerFeeRate    string `json:"broker_fee_rate"`
	MinBrokerFee     string `json:"min_broker_fee"`
	SecFeePerMillion string `json:"sec_fee_per_million"`
	TafPerShare      string `json:"taf_per_share"`
	TafCapPerTrade   string `json:"taf_cap_per_trade"`
	FXSpreadRate     string `json:"fx_spread_rate"`
}

func LoadCostProfile(path string) (CostProfile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return CostProfile{}, fmt.Errorf("read cost profile %q: %w", path, err)
	}
	return ParseCostProfile(raw)
}

func ParseCostProfile(data []byte) (CostProfile, error) {
	var dto costProfileFileDTO
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&dto); err != nil {
		return CostProfile{}, fmt.Errorf("decode cost profile json: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return CostProfile{}, errors.New("cost profile json contains trailing data")
	}

	if _, err := time.Parse("2006-01-02", dto.EffectiveFrom); err != nil {
		return CostProfile{}, fmt.Errorf("invalid effective_from %q (want YYYY-MM-DD): %w", dto.EffectiveFrom, err)
	}
	if dto.KRX.Currency != "KRW" {
		return CostProfile{}, fmt.Errorf("KRX.currency must be KRW, got %q", dto.KRX.Currency)
	}
	if dto.US.Currency != "USD" {
		return CostProfile{}, fmt.Errorf("US.currency must be USD, got %q", dto.US.Currency)
	}

	maxRate := decimal.RequireFromString("0.05")
	maxFXSpread := decimal.RequireFromString("0.10")

	krxFee, err := parseRate("KRX.broker_fee_rate", dto.KRX.BrokerFeeRate, maxRate)
	if err != nil {
		return CostProfile{}, err
	}

	requiredKRXAssets := []AssetType{AssetKOSPI, AssetKOSDAQ, AssetETF}
	sellTaxRates := make(map[AssetType]decimal.Decimal, len(dto.KRX.SellTaxRates))
	for k, v := range dto.KRX.SellTaxRates {
		at := AssetType(k)
		if at != AssetKOSPI && at != AssetKOSDAQ && at != AssetETF {
			return CostProfile{}, fmt.Errorf("unsupported KRX.sell_tax_rates asset type: %q", k)
		}
		rate, err := parseRate("KRX.sell_tax_rates."+k, v, maxRate)
		if err != nil {
			return CostProfile{}, err
		}
		sellTaxRates[at] = rate
	}
	for _, reqAsset := range requiredKRXAssets {
		if _, ok := sellTaxRates[reqAsset]; !ok {
			return CostProfile{}, fmt.Errorf("missing required KRX.sell_tax_rates.%s", reqAsset)
		}
	}

	usFee, err := parseRate("US.broker_fee_rate", dto.US.BrokerFeeRate, maxRate)
	if err != nil {
		return CostProfile{}, err
	}
	usMinFee, err := parseNonNeg("US.min_broker_fee", dto.US.MinBrokerFee)
	if err != nil {
		return CostProfile{}, err
	}
	usSec, err := parseNonNeg("US.sec_fee_per_million", dto.US.SecFeePerMillion)
	if err != nil {
		return CostProfile{}, err
	}
	usTaf, err := parseNonNeg("US.taf_per_share", dto.US.TafPerShare)
	if err != nil {
		return CostProfile{}, err
	}
	usTafCap, err := parseNonNeg("US.taf_cap_per_trade", dto.US.TafCapPerTrade)
	if err != nil {
		return CostProfile{}, err
	}
	if _, err := parseRate("US.fx_spread_rate", dto.US.FXSpreadRate, maxFXSpread); err != nil {
		return CostProfile{}, err
	}

	return CostProfile{
		KRXFeeRate:      krxFee,
		KRXSellTaxRates: sellTaxRates,
		USFeeRate:       usFee,
		USMinFee:        usMinFee,
		USSecPerMillion: usSec,
		USTafPerShare:   usTaf,
		USTafCap:        usTafCap,
	}, nil
}

func parseNonNeg(field, raw string) (decimal.Decimal, error) {
	if raw == "" {
		return decimal.Zero, fmt.Errorf("%s is required", field)
	}
	d, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Zero, fmt.Errorf("invalid decimal %s=%q: %w", field, raw, err)
	}
	if d.IsNegative() {
		return decimal.Zero, fmt.Errorf("%s must be >= 0, got %s", field, d.String())
	}
	return d, nil
}

func parseRate(field, raw string, maxExclusive decimal.Decimal) (decimal.Decimal, error) {
	d, err := parseNonNeg(field, raw)
	if err != nil {
		return decimal.Zero, err
	}
	if !d.LessThan(maxExclusive) {
		return decimal.Zero, fmt.Errorf("%s=%s exceeds sanity cap (%s)", field, d.String(), maxExclusive.String())
	}
	return d, nil
}
