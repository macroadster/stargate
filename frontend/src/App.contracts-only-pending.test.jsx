import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

// Composition test for the stargate-620j reversal: signed-out viewers run in
// contracts-only mode (hideCleanBlocks=true). The pending tip is not a
// smart-contract block, but it is the head of the chain — it must stay in the
// rail (block.isFuture || blockHasSmartContract), next to the hero's Open
// Contracts presentation. The old "show the pending tip once" filter made
// the future block disappear from the list when selected.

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

describe('contracts-only rail keeps the pending tip (stargate-620j reversal)', () => {
  it('shows the pending tip in the rail for signed-out viewers', () => {
    render(<MainContent />);

    // The hero presents Open Contracts…
    expect(screen.getByTestId('open-contracts-view')).toBeInTheDocument();
    // …and the rail carries the pending tip even in contracts-only mode:
    // it is not a smart-contract block, but it is the head of the chain.
    expect(screen.getByText('Pending Block')).toBeInTheDocument();
    // "Block 168881" appears twice — the hero header and the rail card.
    expect(screen.getAllByText('Block 168881')).toHaveLength(2);
    // Contract blocks still render alongside it.
    expect(screen.getByText('Block 168880')).toBeInTheDocument();
  });
});