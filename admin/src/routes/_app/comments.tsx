import { createFileRoute } from '@tanstack/react-router';
import { CommentSearch, CommentsModeration } from '../../comments-page';

export const Route = createFileRoute('/_app/comments')({
  validateSearch: CommentSearch,
  component: CommentsRoute,
});

function CommentsRoute() {
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  return <CommentsModeration search={search} onSearch={(update, options) => void navigate({ search: update, ...options })} />;
}
