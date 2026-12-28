import React from 'react';
import { render, screen, fireEvent } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

// Composition test for stargate-4sml: stargate-620j removed the pending tip
// from the history rail to fix the double-display, which also removed the
// only in-app affordance for returning to the Open Contracts (pending) view.
// The confirmed-block hero must carry that affordance: an "Open Contracts"
// link that selects the pending tip and navigates to /pending through the
// normal click path (so route-sync does not bounce it back).

vi.mock('./context/AuthContext', () => ({
  AuthProvider: ({ children }) => children,
  useAuth: () => ({ auth: { apiKey: '', wallet: '', email: '' }, signOut: () => {} }),
}));

vi.mock('./context/ThemeContext', () => ({
  ThemeProvider: ({ children }) => children,
  useTheme: () => ({ isDarkMode: false, useSystemTheme: false, setTheme: () => {} }),
}));

// Hoisted so the react-router-dom / useBlocks mock factories (invoked while
// ./App is imported) can reference the shared spies + fixtures without a
// TDZ error. Per-test state (heightParam / pathname / selectedBlock) is
// mutated before each render; the factories read it at render time.
const { mocks } = vi.hoisted(() => {
  const pendingTip = {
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
  };
  const historyBlock = {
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
  };
  return {
    mocks: {
      pendingTip,
      historyBlock,
      navigateSpy: vi.fn(),
      handleBlockSelectSpy: vi.fn(),
      heightParam: '168880',
      pathname: '/block/168880',
      selectedBlock: historyBlock,
    },
  };
});

vi.mock('react-router-dom', () => ({
  Routes: ({ children }) => <div>{children}</div>,
  Route: ({ element }) => element || null,
  useParams: () => ({ height: mocks.heightParam }),
  useNavigate: () => mocks.navigateSpy,
  useLocation: () => ({ pathname: mocks.pathname }),
}));

vi.mock('./hooks/useBlocks', () => ({
  useBlocks: () => ({
    blocks: [mocks.pendingTip, mocks.historyBlock],
    selectedBlock: mocks.selectedBlock,
    isUserNavigating: false,
    isInitializing: false,
    hasNewer: false,
    handleBlockSelect: mocks.handleBlockSelectSpy,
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

// Stub the Open Contracts list so the test focuses on the hero affordance
// instead of the contracts fetch.
vi.mock('./components/Block/OpenContractsView', () => ({
  default: () => <div data-testid="open-contracts-view" />,
}));

import { MainContent } from './App';

describe('confirmed-block hero Open Contracts link (stargate-4sml)', () => {
  beforeEach(() => {
    mocks.navigateSpy.mockClear();
    mocks.handleBlockSelectSpy.mockClear();
    // jsdom does not implement scrollIntoView; the URL-navigation effect
    // calls it on the selected card.
    if (!Element.prototype.scrollIntoView) {
      Element.prototype.scrollIntoView = () => {};
    }
  });

  it('renders an Open Contracts link on a confirmed-block page', () => {
    mocks.heightParam = '168880';
    mocks.pathname = '/block/168880';
    mocks.selectedBlock = mocks.historyBlock;
    render(<MainContent />);

    // The confirmed block's contracts are shown (not the pending view)…
    expect(screen.getByText('Smart Contracts')).toBeInTheDocument();
    expect(screen.queryByTestId('open-contracts-view')).not.toBeInTheDocument();
    // …and the hero offers a way back to Open Contracts.
    expect(screen.getByRole('button', { name: /open contracts/i })).toBeInTheDocument();
  });

  it('selects the pending tip and navigates to /pending when clicked', () => {
    mocks.heightParam = '168880';
    mocks.pathname = '/block/168880';
    mocks.selectedBlock = mocks.historyBlock;
    render(<MainContent />);

    fireEvent.click(screen.getByRole('button', { name: /open contracts/i }));

    // Selection-first: the pending tip is selected through the normal click
    // path, then the route follows to /pending (route-sync keeps it there).
    expect(mocks.handleBlockSelectSpy).toHaveBeenCalledWith(
      expect.objectContaining({ height: 168881, isFuture: true })
    );
    expect(mocks.navigateSpy).toHaveBeenCalledWith('/pending');
  });

  it('does not render the link on the pending view', () => {
    mocks.heightParam = undefined;
    mocks.pathname = '/pending';
    mocks.selectedBlock = mocks.pendingTip;
    render(<MainContent />);

    // The hero is the pending tip and Open Contracts is already the view.
    expect(screen.getByText('Block 168881')).toBeInTheDocument();
    expect(screen.getByTestId('open-contracts-view')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /open contracts/i })).not.toBeInTheDocument();
  });
});