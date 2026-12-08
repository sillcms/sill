import { zodResolver } from '@hookform/resolvers/zod';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { createFileRoute, useNavigate } from '@tanstack/react-router';
import { useForm } from 'react-hook-form';
import { z } from 'zod';
import { ApiError, login, sessionQuery } from '../api';

export const Route = createFileRoute('/login')({
  component: LoginPage,
});

// Sign-in checks only that the fields are filled: the server decides whether a
// password is right, and older accounts may predate the reset-time length rule.
const LoginSchema = z.object({
  email: z.email('Enter your email address.'),
  password: z.string().min(1, 'Enter your password.'),
});
type LoginForm = z.infer<typeof LoginSchema>;

function LoginPage() {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const {
    register,
    handleSubmit,
    formState: { errors },
  } = useForm<LoginForm>({
    resolver: zodResolver(LoginSchema),
    defaultValues: { email: '', password: '' },
  });
  const signIn = useMutation({
    mutationFn: (values: LoginForm) => login(values.email, values.password),
    meta: { errorToast: false },
    onSuccess: (user) => {
      queryClient.setQueryData(sessionQuery.queryKey, user);
      void navigate({ to: '/' });
    },
  });
  // A failed sign-in marks both inputs: saying which one was wrong would
  // tell an attacker which emails have accounts.
  const serverError =
    signIn.error instanceof ApiError ? signIn.error.message : signIn.error ? 'Could not reach the server.' : '';

  return (
    <main className="auth-page">
      <form
        className="auth-form"
        onSubmit={handleSubmit(
          (values) => signIn.mutate(values),
          () => signIn.reset(),
        )}
        aria-labelledby="login-title"
        noValidate
      >
        <h1 id="login-title">Log in</h1>
        <div role="alert" id="login-error" className="form-error">
          {serverError}
        </div>
        <label htmlFor="email">Email</label>
        <input
          id="email"
          type="email"
          autoComplete="username"
          required
          {...register('email')}
          aria-invalid={serverError || errors.email ? true : undefined}
          aria-describedby={serverError ? 'login-error' : errors.email ? 'email-error' : undefined}
        />
        {errors.email && (
          <p id="email-error" className="form-error">
            {errors.email.message}
          </p>
        )}
        <label htmlFor="password">Password</label>
        <input
          id="password"
          type="password"
          autoComplete="current-password"
          required
          {...register('password')}
          aria-invalid={serverError || errors.password ? true : undefined}
          aria-describedby={serverError ? 'login-error' : errors.password ? 'password-error' : undefined}
        />
        {errors.password && (
          <p id="password-error" className="form-error">
            {errors.password.message}
          </p>
        )}
        <button type="submit" disabled={signIn.isPending}>
          {signIn.isPending ? 'Logging in…' : 'Log in'}
        </button>
        <p className="hint">Forgot your password? Ask an administrator for a reset link.</p>
      </form>
    </main>
  );
}
