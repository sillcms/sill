import { ApiError } from './api';

// The server said this person may not read it, so what a query read before has
// to go.
export const isRefused = (error: unknown) => error instanceof ApiError && error.status === 403;
