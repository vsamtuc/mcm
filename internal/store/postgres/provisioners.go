package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func (s *Store) ListProvisioners(ctx context.Context) ([]resource.ProvisionerInfo, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,name,type FROM provisioners ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []resource.ProvisionerInfo{}
	for rows.Next() {
		var p resource.ProvisionerInfo
		if err := rows.Scan(&p.ID, &p.Name, &p.Type); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func provisionerError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505":
			return resource.ErrDuplicateName
		case "23503":
			return resource.ErrInUse
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return resource.ErrNotFound
	}
	return err
}

func (s *Store) CreateProvisioner(ctx context.Context, p resource.ProvisionerRecord) (resource.ProvisionerRecord, error) {
	if p.Type == resource.NullType {
		return resource.ProvisionerRecord{}, resource.ErrBuiltin
	}
	err := s.db.QueryRowContext(ctx, "INSERT INTO provisioners(name,type,spec) VALUES($1,$2,$3) RETURNING id", p.Name, p.Type, p.Spec).Scan(&p.ID)
	return p, provisionerError(err)
}

func (s *Store) UpdateProvisioner(ctx context.Context, p resource.ProvisionerRecord) error {
	if p.ID == 0 {
		return resource.ErrBuiltin
	}
	return provisionerError(s.db.QueryRowContext(ctx, "UPDATE provisioners SET name=$2,spec=$3 WHERE id=$1 AND type=$4 RETURNING id", p.ID, p.Name, p.Spec, p.Type).Scan(&p.ID))
}

func (s *Store) DeleteProvisioner(ctx context.Context, id int64) error {
	if id == 0 {
		return resource.ErrBuiltin
	}
	return provisionerError(s.db.QueryRowContext(ctx, "DELETE FROM provisioners WHERE id=$1 RETURNING id", id).Scan(&id))
}
