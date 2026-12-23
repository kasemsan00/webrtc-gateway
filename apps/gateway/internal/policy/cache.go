package policy

import (
	"context"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Key struct {
	Domain    string
	Port      int
	Transport string
}

func Endpoint(host string, port int, transport string) Key {
	return Key{strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), "."), port, strings.ToLower(strings.TrimSpace(transport))}
}

type Rule struct {
	Routing string
	Profile string
	Version int64
}
type Snapshot struct {
	Rules    map[Key]Rule
	Revision int64
}

func (s *Snapshot) Rule(k Key) Rule {
	if r, ok := s.Rules[k]; ok {
		return r
	}
	return Rule{Profile: "inherit", Routing: "standard"}
}

type Detail struct{ ID, Configured, Audio, Video, Requested, Actual, Reason string }
type Cache struct {
	DB      *pgxpool.Pool
	node    string
	current atomic.Pointer[Snapshot]
	mu      sync.Mutex
	records chan Detail
}

func (c *Cache) View() *Snapshot {
	if c != nil {
		if s := c.current.Load(); s != nil {
			return s
		}
	}
	return &Snapshot{}
}
func (c *Cache) Record(d Detail) {
	if c == nil || d.ID == "" || d.Configured == "" {
		return
	}
	select {
	case c.records <- d:
	default:
		log.Print("SIP profile history queue full")
	}
}
func Start(ctx context.Context, db *pgxpool.Pool, node string) *Cache {
	if db == nil {
		return nil
	}
	c := &Cache{DB: db, node: node, records: make(chan Detail, 2048)}
	c.refresh(ctx)
	go c.watch(ctx)
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		gc := time.NewTicker(time.Hour)
		defer gc.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-gc.C:
				_, _ = db.Exec(ctx, "DELETE FROM sip_call_profiles WHERE created_at<now()-interval '30 days'")
			case <-t.C:
				c.refresh(ctx)
			case d := <-c.records:
				q, cancel := context.WithTimeout(ctx, 3*time.Second)
				_, e := db.Exec(q, "INSERT INTO sip_call_profiles(session_id,configured,audio,video,requested,actual,reason) VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING", d.ID, d.Configured, d.Audio, d.Video, d.Requested, d.Actual, d.Reason)
				cancel()
				if e != nil {
					log.Print("SIP profile history unavailable")
				}
			}
		}
	}()
	return c
}
func (c *Cache) watch(ctx context.Context) {
	for ctx.Err() == nil {
		conn, err := pgx.ConnectConfig(ctx, c.DB.Config().ConnConfig.Copy())
		if err == nil {
			_, err = conn.Exec(ctx, "LISTEN sip_media_changed")
			for err == nil {
				_, err = conn.WaitForNotification(ctx)
				if err == nil {
					c.refresh(ctx)
				}
			}
			conn.Close(context.Background())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}
func (c *Cache) refresh(ctx context.Context) {
	if err := c.Refresh(ctx); err != nil {
		log.Print("SIP policy sync unavailable, keeping last snapshot")
	}
}
func (c *Cache) Refresh(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	q, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	rows, e := c.DB.Query(q, "SELECT domain,port,transport,profile,version,routing FROM sip_server_media_policies")
	if e != nil {
		return e
	}
	defer rows.Close()
	s := &Snapshot{Rules: make(map[Key]Rule)}
	for rows.Next() {
		var k Key
		var r Rule
		if e = rows.Scan(&k.Domain, &k.Port, &k.Transport, &r.Profile, &r.Version, &r.Routing); e != nil {
			return e
		}
		s.Rules[k] = r
		s.Revision = max(s.Revision, r.Version)
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	c.current.Store(s)
	_, e = c.DB.Exec(q, "INSERT INTO sip_media_nodes VALUES($1,$2,now()) ON CONFLICT(node) DO UPDATE SET revision=excluded.revision,seen=now()", c.node, s.Revision)
	return e
}
