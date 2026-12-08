import { useSuspenseQuery } from '@tanstack/react-query';
import { createFileRoute } from '@tanstack/react-router';
import { sessionQuery } from '../../api';

export const Route = createFileRoute('/_app/')({
  component: Home,
});

function Home() {
  const { data: user } = useSuspenseQuery(sessionQuery);
  return <h1>Welcome, {user.name}</h1>;
}
