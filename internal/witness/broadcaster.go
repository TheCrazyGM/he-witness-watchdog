package witness

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/srbde/hive-anther/client"
	"github.com/srbde/hive-anther/crypto"
	"github.com/srbde/hive-anther/transaction"

	"github.com/TheCrazyGM/he-witness-watchdog/internal/config"
)

// Broadcaster broadcasts Hive-Engine witness registration custom_json ops using hive-anther.
type Broadcaster struct {
	cfg *config.Config
}

// NewBroadcaster creates a hive-anther witness broadcaster from Config.
func NewBroadcaster(cfg *config.Config) *Broadcaster {
	return &Broadcaster{cfg: cfg}
}

type sscAction struct {
	ContractName    string         `json:"contractName"`
	ContractAction  string         `json:"contractAction"`
	ContractPayload map[string]any `json:"contractPayload"`
}

// Register broadcasts `witnesses.register` with `enabled: true` using active authority.
func (b *Broadcaster) Register(_ context.Context) (string, error) {
	pubKey, err := crypto.WIFToPublicKey(b.cfg.ActiveSigningKey)
	if err != nil {
		return "", fmt.Errorf("derive public signing key from WIF: %w", err)
	}

	contractPayload := map[string]any{
		"RPCPort":    b.cfg.RPCPort,
		"P2PPort":    b.cfg.P2PPort,
		"signingKey": pubKey,
		"enabled":    true,
	}
	if b.cfg.NodeIP != "" {
		contractPayload["IP"] = b.cfg.NodeIP
	} else {
		contractPayload["domain"] = b.cfg.NodeDomain
	}

	jsonBytes, err := json.Marshal(sscAction{
		ContractName:    "witnesses",
		ContractAction:  "register",
		ContractPayload: contractPayload,
	})
	if err != nil {
		return "", fmt.Errorf("marshal witnesses.register payload: %w", err)
	}

	hiveClient := client.NewClient(b.cfg.StreamNodes, 10)
	tx := transaction.NewTransaction(hiveClient)
	tx.AppendOp(&transaction.CustomJSON{
		ID:                   "ssc-" + b.cfg.ChainID,
		JSON:                 string(jsonBytes),
		RequiredAuths:        []string{b.cfg.Account},
		RequiredPostingAuths: []string{},
	})

	if err := tx.Sign(b.cfg.ActiveSigningKey); err != nil {
		return "", fmt.Errorf("sign witnesses.register tx: %w", err)
	}

	res, err := tx.Broadcast()
	if err != nil {
		return "", fmt.Errorf("broadcast witnesses.register tx: %w", err)
	}

	if m, ok := res.(map[string]any); ok {
		if id, ok := m["id"].(string); ok && id != "" {
			return id, nil
		}
	}
	txID, err := tx.ID()
	if err != nil {
		return "", nil
	}
	return txID, nil
}
