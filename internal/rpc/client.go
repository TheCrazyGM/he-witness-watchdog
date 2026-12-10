package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Status represents the Hive-Engine blockchain.getStatus response.
type Status struct {
	LastBlockNumber           int64  `json:"lastBlockNumber"`
	LastHash                  string `json:"lastHash"`
	LastParsedHiveBlockNumber int64  `json:"lastParsedHiveBlockNumber"`
	LastVerifiedBlockNumber   int64  `json:"lastVerifiedBlockNumber"`
	SSCNodeVersion            string `json:"SSCnodeVersion"`
}

// BlockInfo represents the subset of blockchain.getBlockInfo we compare for fork detection.
type BlockInfo struct {
	BlockNumber  int64  `json:"blockNumber"`
	Hash         string `json:"hash"`
	DatabaseHash string `json:"databaseHash"`
}

// WitnessRecord represents an entry in the witnesses.witnesses contract table.
type WitnessRecord struct {
	Account            string `json:"account"`
	Enabled            bool   `json:"enabled"`
	MissedRounds       int    `json:"missedRounds"`
	MissedRoundsInARow int    `json:"missedRoundsInARow"`
	VerifiedRounds     int    `json:"verifiedRounds"`
	LastRoundVerified  *int64 `json:"lastRoundVerified"`
	LastBlockVerified  *int64 `json:"lastBlockVerified"`
	Domain             string `json:"domain"`
	IP                 string `json:"IP"`
	RPCPort            int    `json:"RPCPort"`
	P2PPort            int    `json:"P2PPort"`
	SigningKey         string `json:"signingKey"`
}

// Client queries Hive-Engine JSON-RPC endpoints.
type Client struct {
	httpClient *http.Client
}

// NewClient constructs an HTTP JSON-RPC client with the given request timeout.
func NewClient(timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &Client{
		httpClient: &http.Client{Timeout: timeout},
	}
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type rpcResponse struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *Client) call(ctx context.Context, endpoint, method string, params any, out any) error {
	payload, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return fmt.Errorf("marshal rpc request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build rpc request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read rpc response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("rpc http %d from %s: %s", resp.StatusCode, endpoint, strings.TrimSpace(string(body)))
	}

	var rpcResp rpcResponse
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return fmt.Errorf("decode rpc envelope from %s: %w", endpoint, err)
	}
	if rpcResp.Error != nil {
		return fmt.Errorf("rpc error %d from %s: %s", rpcResp.Error.Code, endpoint, rpcResp.Error.Message)
	}
	if len(rpcResp.Result) == 0 || string(rpcResp.Result) == "null" {
		return nil
	}
	if err := json.Unmarshal(rpcResp.Result, out); err != nil {
		return fmt.Errorf("decode rpc result from %s: %w", endpoint, err)
	}
	return nil
}

// GetStatus queries <baseURL>/blockchain getStatus.
func (c *Client) GetStatus(ctx context.Context, baseURL string) (*Status, error) {
	var status Status
	endpoint := strings.TrimRight(baseURL, "/") + "/blockchain"
	if err := c.call(ctx, endpoint, "getStatus", map[string]any{}, &status); err != nil {
		return nil, err
	}
	if status.LastBlockNumber == 0 {
		return nil, fmt.Errorf("empty getStatus response from %s", baseURL)
	}
	return &status, nil
}

// GetBlockInfo queries <baseURL>/blockchain getBlockInfo for a block height.
func (c *Client) GetBlockInfo(ctx context.Context, baseURL string, blockNumber int64) (*BlockInfo, error) {
	var info BlockInfo
	endpoint := strings.TrimRight(baseURL, "/") + "/blockchain"
	if err := c.call(ctx, endpoint, "getBlockInfo", map[string]any{"blockNumber": blockNumber}, &info); err != nil {
		return nil, err
	}
	if info.Hash == "" {
		return nil, fmt.Errorf("block %d not found on %s", blockNumber, baseURL)
	}
	return &info, nil
}

// GetWitness queries <baseURL>/contracts findOne for witnesses.witnesses.
func (c *Client) GetWitness(ctx context.Context, baseURL, account string) (*WitnessRecord, error) {
	var record WitnessRecord
	endpoint := strings.TrimRight(baseURL, "/") + "/contracts"
	params := map[string]any{
		"contract": "witnesses",
		"table":    "witnesses",
		"query":    map[string]string{"account": account},
	}
	if err := c.call(ctx, endpoint, "findOne", params, &record); err != nil {
		return nil, err
	}
	if record.Account == "" {
		return nil, fmt.Errorf("witness %q not found on %s", account, baseURL)
	}
	return &record, nil
}

// FirstHealthyRef tries refURLs in order and returns the first responding baseURL + status.
func (c *Client) FirstHealthyRef(ctx context.Context, refURLs []string) (string, *Status, error) {
	var errs []error
	for _, u := range refURLs {
		st, err := c.GetStatus(ctx, u)
		if err == nil {
			return u, st, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", u, err))
	}
	return "", nil, fmt.Errorf("all reference RPC nodes failed: %w", errors.Join(errs...))
}
