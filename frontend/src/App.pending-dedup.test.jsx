import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

// Homepage composition test for stargate-620j: the pending tip must appear
// exactly once — as the large hero section that leads into Open Contracts —
// and must not also appear as the first card of the history rail.

vi.mock('./context/AuthContext', () => ({
  AuthProvider: ({ children }) => children,
  useAuth: () => ({ auth: { apiKey: '', wallet: '', email: '' }, signOut: () => {} }),
}));

vi.mock('./context/ThemeContext', () => ({
  ThemeProvider: ({ children }) => children,
  useTheme: () => ({ isDarkMode: false, useSystemTheme: false, setTheme: () => {} }),
}));

vi.mock('react-router-dom', () => ({
  Routes: ({ children }) => <div>{children}</div>,
  Route: ({ element }) => element || null,
  useParams: () => ({}),
  useNavigate: () => () => {},
  useLocation: () => ({ pathname: '/pending' }),
}));

// Hoisted so the useBlocks mock factory (invoked while ./App is imported)
// can reference the shared fixtures without a TDZ error.
const { pendingTip, historyBlock } = vi.hoisted(() => ({
  pendingTip: {
    height: 168881,
    timestamp: Math.floor(Date.now() / 1000) + 600,
    hash: 'pending...',
    isFuture: true,
    tx_count: 0,
    smart_contract_count: 0,
    inscription_count: 0,
    has_images: false,
    smart_contracts: [],
    witness_images: [],
  },
  historyBlock: {
    height: 168880,
    timestamp: Math.floor(Date.now() / 1000) - 600,
    hash: 'block-168880',
    tx_count: 12,
    smart_contract_count: 1,
    has_smart_contract: true,
    inscription_count: 0,
    has_images: true,
    smart_contracts: [],
    witness_images: [],
  },
}));

vi.mock('./hooks/useBlocks', () => ({
  useBlocks: () => ({
    blocks: [pendingTip, historyBlock],
    selectedBlock: pendingTip,
    isUserNavigating: false,
    isInitializing: false,
    hasNewer: false,
    handleBlockSelect: () => {},
    setSelectedBlock: () => {},
    setIsUserNavigating: () => {},
    setManualHeight: () => {},
    loadMoreBlocks: () => {},
    loadNewerBlocks: () => {},
    refreshBlocks: () => {},
    hasMore: false,
    nextCursor: null,
  }),
}));

vi.mock('./hooks/useInscriptions', () => ({
  useInscriptions: () => ({
    inscriptions: [],
    hasMoreImages: false,
    loadMoreInscriptions: () => {},
    isLoading: false,
    error: null,
  }),
}));

// Stub the hero's Open Contracts lead-in so the test focuses on the homepage
// composition instead of the contracts fetch.
vi.mock('./components/Block/OpenContractsView', () => ({
  default: () => <div data-testid="open-contracts-view" />,
}));

import { MainContent } from './App';

describe('homepage pending-block dedup (stargate-620j)', () => {
  it('shows the pending tip once, in the hero rather than the history rail', () => {
    render(<MainContent />);

    // The hero is the pending tip's single presentation and still leads
    // into Open Contracts.
    expect(screen.getAllByText('Block 168881')).toHaveLength(1);
    expect(screen.getByTestId('open-contracts-view')).toBeInTheDocument();

    // The history rail carries real blocks only — no pending card.
    expect(screen.queryByText('Pending Block')).not.toBeInTheDocument();
    expect(screen.getByText('Block 168880')).toBeInTheDocument();
  });
});