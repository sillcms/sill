import { Link } from '@tanstack/react-router';
import type { ReactNode } from 'react';
import { type Profile } from './api';
import { can } from './capabilities';
import { Page, PageHeader } from './ui/Page';
import './account.css';

export function AccountSecurityPage({
  profile,
  title,
  sub,
  actions,
  className,
  children,
}: {
  profile: Profile | undefined;
  title: string;
  sub: string;
  actions?: ReactNode;
  className?: string;
  children: ReactNode;
}) {
  const isAdmin = profile ? can(profile, 'settings:manage') : false;
  return (
    <Page className={`security-page ${className ?? ''}`}>
      <PageHeader title={title} sub={sub} actions={actions} />
      <div className="security-layout">
        <nav className="security-nav" aria-label="Security">
          <p className="security-nav-label">Your account</p>
          <Link to="/account" activeOptions={{ exact: true }} activeProps={{ 'aria-current': 'page' }}>Profile</Link>
          <Link to="/account/sign-in" activeProps={{ 'aria-current': 'page' }}>Password and sign-in</Link>
          <Link to="/account/security" activeProps={{ 'aria-current': 'page' }}>Two-step and passkeys</Link>
          <Link to="/account/sessions" activeProps={{ 'aria-current': 'page' }}>Sessions</Link>
          <Link to="/account/login-history" activeProps={{ 'aria-current': 'page' }}>Login history</Link>
          {isAdmin && (
            <>
              <p className="security-nav-label">Whole site · admins</p>
              <Link to="/security" activeProps={{ 'aria-current': 'page' }}>Sign-in policies</Link>
            </>
          )}
        </nav>
        <div className="security-content" data-screen-body>{children}</div>
      </div>
    </Page>
  );
}
