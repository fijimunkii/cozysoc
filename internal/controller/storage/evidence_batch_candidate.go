package storage

import (
	"context"
	"database/sql"
	"runtime"
	"sync"
	"sync/atomic"
)

// evidenceBatchCandidate contains bounded SQL routing metadata. Original records
// are usable only after every selected-payload/index check succeeds.
type evidenceBatchCandidate struct {
	ID, SourceID, GroupID                              int64
	Entries                                            int
	NextExpiry, FirstClaim, LastClaim, LastClaimExpiry int64
	Data                                               []byte
	Sensor, Stream                                     string
}

func (b evidenceBatchCandidate) records(ctx context.Context, tx *sql.Tx, scope string) ([]EvidenceBatchRecord, error) {
	records, err := DecodeEvidenceBatch(b.Data)
	if err != nil {
		return nil, err
	}
	return b.verify(ctx, tx, scope, records)
}

// verify runs the checks records makes after decoding, on records that
// DecodeEvidenceBatch returned for b.Data.
func (b evidenceBatchCandidate) verify(ctx context.Context, tx *sql.Tx, scope string, records []EvidenceBatchRecord) ([]EvidenceBatchRecord, error) {
	if len(records) != b.Entries || nextEvidenceBatchExpiry(records) != b.NextExpiry {
		return nil, ErrEvidenceBatchData
	}
	if err := validateEvidenceBatchClaimTimes(records); err != nil {
		return nil, err
	}
	first, last, expiry := evidenceBatchClaimBounds(records)
	if first != b.FirstClaim || last != b.LastClaim || expiry != b.LastClaimExpiry {
		return nil, ErrEvidenceBatchData
	}
	// DecodeEvidenceBatch has validated each record; check only its source.
	for _, record := range records {
		if err := validateRetainedBatchSource(record, scope, b.Sensor, b.Stream); err != nil {
			return nil, err
		}
	}
	if err := validateEvidenceBatchIdentityGroup(ctx, tx, b.GroupID, b.SourceID, records); err != nil {
		return nil, err
	}
	if err := validateEvidenceBatchLookups(ctx, tx, b.ID, b.SourceID, records); err != nil {
		return nil, err
	}
	return records, nil
}

// activityDecodeChunk bounds how many candidates one activity read holds
// decoded at once. Tests change it to cross chunk boundaries.
var activityDecodeChunk = 32

type decodedEvidenceBatch struct {
	records []EvidenceBatchRecord
	err     error
}

// decodeEvidenceBatchCandidates runs DecodeEvidenceBatch on each candidate's
// data. DecodeEvidenceBatch is a pure function of those bytes, so the work is
// spread over the available CPUs; results keep the candidates' order.
func decodeEvidenceBatchCandidates(candidates []evidenceBatchCandidate) []decodedEvidenceBatch {
	results := make([]decodedEvidenceBatch, len(candidates))
	workers := min(runtime.GOMAXPROCS(0), len(candidates))
	if workers <= 1 {
		for i, b := range candidates {
			results[i].records, results[i].err = DecodeEvidenceBatch(b.Data)
		}
		return results
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(candidates) {
					return
				}
				results[i].records, results[i].err = DecodeEvidenceBatch(candidates[i].Data)
			}
		}()
	}
	wg.Wait()
	return results
}
