package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/feed"
)

// WorkArticle keeps the last published version and an independently retryable
// input. A failed new version never replaces its previously published version.
type WorkArticle struct {
	Raw       feed.Item
	RawHash   string
	Ready     *feed.Item
	ReadyHash string
	SeenAt    time.Time
}

type SourceWork struct {
	Title   string
	SiteURL string
	Items   map[int64]WorkArticle
}

type RefreshProgress struct {
	Ready int `json:"ready"`
	Pending int `json:"pending"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *Store) LoadSourceWork(ctx context.Context, sourceID, key string) (SourceWork, error) {
	work := SourceWork{Items: map[int64]WorkArticle{}}
	if !s.Enabled() { return work, nil }
	var payload []byte
	err := s.db.QueryRowContext(ctx, `SELECT payload FROM source_refresh WHERE source_id=$1 AND config_key=$2`,sourceID,key).Scan(&payload)
	if errors.Is(err,sql.ErrNoRows) { return work,nil }
	if err != nil { return work,err }
	if err := json.Unmarshal(payload,&work); err != nil { return work,err }
	if work.Items == nil { work.Items=map[int64]WorkArticle{} }
	return work,nil
}

func (s *Store) SaveSourceWork(ctx context.Context, sourceID, key string, work SourceWork) error {
	if !s.Enabled() {return nil}
	payload,err:=json.Marshal(work)
	if err!=nil{return err}
	if len(payload)>12<<20{return fmt.Errorf("source work exceeds storage budget")}
	ready,pending:=0,0
	for _,it:=range work.Items {
		if it.Ready!=nil {ready++}
		if it.Ready==nil||it.ReadyHash!=it.RawHash {pending++}
	}
	_,err=s.db.ExecContext(ctx,`INSERT INTO source_refresh(source_id,config_key,payload,ready_count,pending_count,updated_at)
		VALUES($1,$2,$3::jsonb,$4,$5,NOW())
		ON CONFLICT(source_id,config_key) DO UPDATE SET payload=EXCLUDED.payload,ready_count=EXCLUDED.ready_count,pending_count=EXCLUDED.pending_count,updated_at=NOW()`,sourceID,key,string(payload),ready,pending)
	return err
}

func (s *Store) ListRefreshProgress(ctx context.Context) (map[string]RefreshProgress,error) {
	out:=map[string]RefreshProgress{}
	if !s.Enabled(){return out,nil}
	rows,err:=s.db.QueryContext(ctx,`SELECT DISTINCT ON(source_id) source_id,ready_count,pending_count,updated_at FROM source_refresh ORDER BY source_id,updated_at DESC`)
	if err!=nil{return out,err}
	defer rows.Close()
	for rows.Next(){var id string;var p RefreshProgress;if err:=rows.Scan(&id,&p.Ready,&p.Pending,&p.UpdatedAt);err!=nil{return out,err};out[id]=p}
	return out,rows.Err()
}

// Content-addressed chunks survive restarts; only completed, validated chunks
// are saved. No model key, API credentials or original prompts are stored.
func (s *Store) LoadTranslationChunks(ctx context.Context, keys []string) (map[string]string,error) {
	out:=map[string]string{}
	if !s.Enabled()||len(keys)==0{return out,nil}
	args:=make([]any,len(keys));params:=make([]string,len(keys))
	for i,k:=range keys{args[i]=k;params[i]=fmt.Sprintf("$%d",i+1)}
	rows,err:=s.db.QueryContext(ctx,`SELECT cache_key,translated FROM translation_chunks WHERE created_at>NOW()-INTERVAL '7 days' AND cache_key IN (`+strings.Join(params,",")+`)`,args...)
	if err!=nil{return out,err}
	defer rows.Close()
	for rows.Next(){var k,v string;if err:=rows.Scan(&k,&v);err!=nil{return out,err};out[k]=v}
	return out,rows.Err()
}

func (s *Store) SaveTranslationChunks(ctx context.Context, values map[string]string) error {
	if !s.Enabled()||len(values)==0{return nil}
	tx,err:=s.db.BeginTx(ctx,nil);if err!=nil{return err};defer tx.Rollback()
	for k,v:=range values {
		if strings.TrimSpace(v)==""||len(v)>256<<10{continue}
		if _,err:=tx.ExecContext(ctx,`INSERT INTO translation_chunks(cache_key,translated,created_at) VALUES($1,$2,NOW()) ON CONFLICT(cache_key) DO UPDATE SET translated=EXCLUDED.translated,created_at=NOW()`,k,v);err!=nil{return err}
	}
	return tx.Commit()
}

func (s *Store) PruneRefreshCache(ctx context.Context) error {
	if !s.Enabled(){return nil}
	_,err:=s.db.ExecContext(ctx,`DELETE FROM source_refresh WHERE updated_at<NOW()-INTERVAL '7 days'`)
	if err!=nil{return err}
	_,err=s.db.ExecContext(ctx,`DELETE FROM translation_chunks WHERE created_at<NOW()-INTERVAL '7 days'`)
	return err
}
