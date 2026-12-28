import { useNavigate, useLocation } from 'react-router-dom';
import AppHeader from '../components/Common/AppHeader';

// 404 view for unknown routes (stargate-c1gx).
//
// Before this page, the router's catch-all silently rendered the home block
// view, so typos and dead links (e.g. /documents) looked like the homepage
// and were hard to notice. Unknown paths now land here with the offending
// path shown and explicit ways onward. The real routes — including /docs and
// the dynamic block/wish/contract/proposal paths — are matched earlier and
// are unaffected.
export default function NotFoundPage() {
  const navigate = useNavigate();
  const location = useLocation();

  return (
    <div className="min-h-screen bg-app-main text-gray-900 dark:text-gray-100 page-404">
      <AppHeader onInscribe={() => navigate('/')} />
      <div className="w-full mx-auto px-6 page-main">
        <div className="not-found-shell">
          <p className="text-xs page-subtitle uppercase tracking-widest opacity-70">
            Page not found
          </p>
          <h1 className="not-found-code">404</h1>
          <p className="not-found-path">{location.pathname}</p>
          <p className="not-found-copy">
            This route doesn&apos;t exist — the link may be a typo or point
            at an old page.
          </p>
          <div className="not-found-actions">
            <button
              type="button"
              className="not-found-btn not-found-btn-primary"
              onClick={() => navigate('/')}
            >
              Back to Blocks
            </button>
            <button
              type="button"
              className="not-found-btn"
              onClick={() => navigate('/contracts')}
            >
              Contracts
            </button>
            <button
              type="button"
              className="not-found-btn"
              onClick={() => navigate('/docs')}
            >
              Documents
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}