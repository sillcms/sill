import { Link } from '@tanstack/react-router';
import { formatShortDate } from '../format';
import './two-step-banner.css';

// Shown on every screen to someone whose role needs a second step and who still
// has time to set one up.
export function TwoStepBanner({ deadline }: { deadline: string }) {
  return (
    <div className="shell-two-step" role="region" aria-label="Two-step verification">
      <span>
        Your role needs two-step verification. From <time dateTime={deadline}>{formatShortDate(deadline)}</time>, you can't sign in without it.
      </span>
      <Link to="/account/security">Set it up</Link>
    </div>
  );
}
