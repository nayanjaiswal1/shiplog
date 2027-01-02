// Ids checked before they reach an API path, so a crafted id cannot change the route.
export const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
export const SHA256 = /^[0-9a-f]{64}$/;
/** A template id: a stored template's uuid or a built-in's "builtin:<slug>" (contracts m4 §3.3). */
export const TEMPLATE_ID = /^(?:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|builtin:[a-z0-9][a-z0-9-]{0,49})$/;
