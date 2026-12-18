package store

import "context"

// SetTeamAcceptance records the criteria a team set for itself on a mission
// that came without any (00038). The first team to set them wins; a mission
// that has criteria keeps them.
func (s *Store) SetTeamAcceptance(ctx context.Context, missionID string, criteria []string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE missions SET acceptance = $2, acceptance_by = 'team'
		 WHERE id = $1 AND jsonb_array_length(acceptance) = 0`,
		missionID, acceptanceJSON(criteria))
	if isInvalidInput(err) {
		return ErrNotFound
	}
	return err
}
