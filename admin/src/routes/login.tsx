import { useMutation, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, useNavigate } from '@tanstack/react-router';
import { type FormEvent, useState } from 'react';
import { ApiError, login, sessionQuery } from '../api';

export const Route = createFileRoute('/login')({
  component: LoginPage,
});

function LoginPage() {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const signIn = useMutation({
    mutationFn: () => login(email, password),
    onSuccess: (user) => {
      queryClient.setQueryData(sessionQuery.queryKey, user);
      void navigate({ to: '/' });
    },
  });
  const error = signIn.error instanceof ApiError ? signIn.error.message : signIn.error ? 'Could not reach the server.' : '';

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    signIn.mutate();
  }

  return (
    <main className="auth-page">
      <form className="auth-form" onSubmit={onSubmit} aria-labelledby="login-title" noValidate>
        <h1 id="login-title">Log in</h1>
        <div role="alert" id="login-error" className="form-error">
          {error}
        </div>
        <label htmlFor="email">Email</label>
        <input
          id="email"
          type="email"
          autoComplete="username"
          required
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? 'login-error' : undefined}
        />
        <label htmlFor="password">Password</label>
        <input
          id="password"
          type="password"
          autoComplete="current-password"
          required
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? 'login-error' : undefined}
        />
        <button type="submit" disabled={signIn.isPending}>
          {signIn.isPending ? 'Logging in…' : 'Log in'}
        </button>
        <p className="hint">Forgot your password? Ask an administrator for a reset link.</p>
      </form>
    </main>
  );
}
