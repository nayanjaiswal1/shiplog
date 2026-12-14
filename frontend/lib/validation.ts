// Mirrors backend/internal/manifest ValidSlug / ValidRepo.
export const SLUG_PATTERN = /^[a-z0-9][a-z0-9-]{0,62}$/;
export const REPO_PATTERN = /^[A-Za-z0-9][A-Za-z0-9-]{0,38}\/[A-Za-z0-9._-]{1,100}$/;
