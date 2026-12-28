import { Suspense, lazy, useState, useEffect, useRef, useCallback } from 'react';
import { Check, Copy } from 'lucide-react';
import { Routes, Route, useParams, useNavigate, useLocation } from 'react-router-dom';

import BlockCard from './components/Block/BlockCard';
import InscriptionCard from './components/Inscription/InscriptionCard';
import OpenContractsView from './components/Block/OpenContractsView';
import AppHeader from './components/Common/AppHeader';
import { AuthProvider, useAuth } from './context/AuthContext';
import { ThemeProvider } from './context/ThemeContext';

// Heavy modals / secondary routes — load on demand to keep the main bundle smaller.
const InscribeModal = lazy(() => import('./components/Inscription/InscribeModal'));
const InscriptionModal = lazy(() => import('./components/Inscription/InscriptionModal'));
const DiscoverPage = lazy(() => import('./components/Discover/DiscoverPage'));
const AuthPage = lazy(() => import('./pages/AuthPage'));
const ContractsPage = lazy(() => import('./pages/ContractsPage'));
const DesktopPage = lazy(() => import('./pages/DesktopPage'));
const McpDocsPage = lazy(() => import('./pages/McpDocsPage'));
const DocsPage = lazy(() => import('./pages/DocsPage'));
const NotFoundPage = lazy(() => import('./pages/NotFoundPage'));

// lucide-react 1 dropped brand marks. These strokes match the previous icons.
function BrandIcon({ className, children }) {
  return (
    <svg
      className={className}
      viewBox="0 0 24 24"
      width="24"
      height="24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {children}
    </svg>
  );
}

const RouteFallback = () => (
  <div className="flex min-h-[40vh] items-center justify-center text-sm opacity-70">Loading…</div>
);

import { useBlocks } from './hooks/useBlocks';
import { useInscriptions } from './hooks/useInscriptions';
import { CONTENT_BASE } from './apiBase';
import { apiFetch } from './utils/api';

import { useHorizontalScroll } from './hooks/useHorizontalScroll';
import { blockHasSmartContract, shouldShowInscription } from './components/Inscription/inscriptionUtils';

const HIDE_CLEAN_BLOCKS_KEY = 'stargate.hideCleanBlocks';

const readHideCleanBlocks = (signedIn) => {
  // Unsigned viewers only see blocks that contain smart contracts.
  if (!signedIn) return true;
  try {
    return sessionStorage.getItem(HIDE_CLEAN_BLOCKS_KEY) === '1';
  } catch {
    return false;
  }
};

const writeHideCleanBlocks = (value) => {
  try {
    sessionStorage.setItem(HIDE_CLEAN_BLOCKS_KEY, value ? '1' : '0');
  } catch {
    /* private mode */
  }
};

const formatTimeAgo = (timestamp) => {
  const now = Date.now();
  const blockTime = timestamp * 1000;
  const diffMs = now - blockTime;
  const diffHours = Math.floor(diffMs / 3600000);
  const diffDays = Math.floor(diffHours / 24);
  
  if (diffDays > 0) {
    return `${diffDays} day${diffDays > 1 ? 's' : ''} ago`;
  } else if (diffHours > 0) {
    return `${diffHours} hour${diffHours > 1 ? 's' : ''} ago`;
  } else if (diffMs > 60000) {
    return `${Math.floor(diffMs / 60000)} minute${Math.floor(diffMs / 60000) > 1 ? 's' : ''} ago`;
  } else {
    return 'Just now';
  }
};

// Exported for the homepage composition tests (stargate-620j).
export function MainContent() {
  const { height, wishId, contractId, proposalId } = useParams();
  const navigate = useNavigate();
  const location = useLocation();
  const { auth } = useAuth();
  const [showInscribeModal, setShowInscribeModal] = useState(false);
  const [selectedInscription, setSelectedInscription] = useState(null);
  const [searchQuery, setSearchQuery] = useState('');
  const [searchResults, setSearchResults] = useState(null);
  const [copiedText, setCopiedText] = useState('');
  const sentinelRef = useRef(null);
  const [hideText, setHideText] = useState(true);
  const [hideImages, setHideImages] = useState(true);
  const [pendingRefreshKey, setPendingRefreshKey] = useState(0);
  const isSignedIn = Boolean(auth?.apiKey);
  const [hideCleanBlocks, setHideCleanBlocks] = useState(() => readHideCleanBlocks(isSignedIn));

  useEffect(() => {
    if (!isSignedIn) {
      setHideText(true);
      setHideImages(true);
      setHideCleanBlocks(true);
      try {
        sessionStorage.removeItem(HIDE_CLEAN_BLOCKS_KEY);
      } catch {
        /* private mode */
      }
    }
  }, [isSignedIn]);
  const { elRef: scrollRef, isDragging } = useHorizontalScroll();
  const prevBlocksLengthRef = useRef(0);
  const contractPageLoadsRef = useRef(0);
  const railFadeLeftRef = useRef(null);
  const railFadeRightRef = useRef(null);

  // Edge fades follow the scroll position: hidden while an edge is reached,
  // visible whenever content continues past it (stargate-092e).
  const updateRailFades = useCallback(() => {
    const el = scrollRef.current;
    const left = railFadeLeftRef.current;
    const right = railFadeRightRef.current;
    if (!el || !left || !right) return;
    const maxScroll = el.scrollWidth - el.clientWidth;
    left.style.opacity = el.scrollLeft > 24 ? '1' : '0';
    right.style.opacity = el.scrollLeft < maxScroll - 24 ? '1' : '0';
  }, [scrollRef]);

  const {
    blocks,
    selectedBlock,
    isUserNavigating,
    isInitializing,
    hasNewer,
    handleBlockSelect: originalHandleBlockSelect,
    setSelectedBlock,
    setIsUserNavigating,
    setManualHeight,
    loadMoreBlocks,
    loadNewerBlocks,
    refreshBlocks,
    hasMore: hasMoreBlocks,
    nextCursor: blockPageCursor,
  } = useBlocks(hideCleanBlocks);

  useEffect(() => {
    const newBlock = blocks.find(b => b.isNew);
    if (newBlock && scrollRef.current && blocks.length > prevBlocksLengthRef.current) {
      scrollRef.current.scrollTo({
        left: 0,
        behavior: 'smooth'
      });
    }
    prevBlocksLengthRef.current = blocks.length;
  }, [blocks, scrollRef]);

  // Re-evaluate the rail edge fades whenever the block list changes.
  useEffect(() => {
    updateRailFades();
  }, [blocks, updateRailFades]);

  // Eligible rail blocks: contracts-only mode keeps smart-contract blocks
  // (blockHasSmartContract already skips the pending tip). The pending tip
  // itself is presented once, in the large hero section below — the section
  // that leads into Open Contracts. Keeping it as the first card of the
  // history rail showed the same block twice (stargate-620j).
  const railBlocks = (hideCleanBlocks
    ? blocks.filter(blockHasSmartContract)
    : blocks
  ).filter((block) => !block.isFuture);
  const contractBlockCount = blocks.filter(blockHasSmartContract).length;

  // The pending tip's single presentation is the hero below. A confirmed
  // block's hero offers a way back to the pending tip's Open Contracts
  // view — the pending rail card used to provide that entry point, and
  // stargate-620j removed the card (not the need). Selecting the pending
  // tip first and navigating through the normal click path keeps the
  // route-sync effect from bouncing the view back to /block/:height.
  const pendingTip = blocks.find((block) => block.isFuture);
  const isPendingView =
    selectedBlock?.isFuture ||
    blocks.some((block) => block.isFuture && block.height === selectedBlock?.height);

  // A contracts-only page can be shorter than the rail. Keep asking for the
  // next page of contract blocks until the scroller has something to drag.
  useEffect(() => {
    if (!hideCleanBlocks) {
      contractPageLoadsRef.current = 0;
      return;
    }
    if (isInitializing || !hasMoreBlocks || contractBlockCount >= 12) return;
    // Each page already walks a bounded height span. Stop if contract blocks
    // are so sparse that filling the rail would scan the whole chain.
    if (contractPageLoadsRef.current >= 40) return;
    contractPageLoadsRef.current += 1;
    loadMoreBlocks();
  }, [hideCleanBlocks, isInitializing, hasMoreBlocks, contractBlockCount, blockPageCursor, loadMoreBlocks]);

  // Leave a clean /block/:height when the filter is on. Home and /pending
  // stay on the tip; the rail just stops showing clean history.
  // Judge the loaded summary in the rail. The selected object can stay a
  // placeholder (has_images undefined) even after that summary arrives.
  useEffect(() => {
    if (!hideCleanBlocks || height === undefined) return;
    if (location.pathname === '/pending') return;
    if (wishId || contractId || proposalId) return;
    const targetHeight = Number(height);
    if (!Number.isFinite(targetHeight)) return;
    const summary = blocks.find((block) => block.height === targetHeight);
    if (!summary || summary.isFuture || blockHasSmartContract(summary)) return;
    const next = blocks.find(blockHasSmartContract);
    if (!next || next.height === summary.height) return;
    originalHandleBlockSelect(next);
    navigate(`/block/${next.height}`);
  }, [
    hideCleanBlocks,
    height,
    blocks,
    location.pathname,
    wishId,
    contractId,
    proposalId,
    originalHandleBlockSelect,
    navigate,
  ]);

  const handleBlockSelect = (block) => {
    if (isDragging) return; // Prevent click if a drag occurred
    originalHandleBlockSelect(block);
    // Future/pending tip must stay on /pending so the selection can follow the
    // next tip height when a new block arrives (see pending-route effect below).
    if (block.isFuture) {
      navigate('/pending');
    } else {
      navigate(`/block/${block.height}`);
    }
  };

  const {
    inscriptions,
    hasMoreImages,
    loadMoreInscriptions,
    isLoading: isLoadingInscriptions,
    error: inscriptionsError
  } = useInscriptions(selectedBlock, hideText, hideImages);

  // Show scanning panel only before any real blocks have arrived.
  const milestoneHeights = new Set([0, 174923, 210000, 420000, 481824, 630000, 709632, 840000]);
  const scannedBlocks = blocks.filter(b => !b.isFuture && !milestoneHeights.has(b.height));
  const isEarlyScanning = scannedBlocks.length === 0;

  // Hide text / image inscriptions independently. Stego and smart-contract images stay
  // visible when hide-images is on (they are the point of the Smart Contracts grid).
  const filteredInscriptions = inscriptions.filter((inscription) =>
    shouldShowInscription(inscription, { hideText, hideImages })
  );

  // Track if we're navigating via URL to prevent loops
  const urlNavigatedHeightRef = useRef(null);
  const lastUrlNavTimeRef = useRef(0);

  // Reset URL navigation ref when leaving block route
  useEffect(() => {
    if (!height) {
      urlNavigatedHeightRef.current = null;
    }
  }, [height]);

  // Handle URL navigation to specific block
  useEffect(() => {
    if (height && !searchResults && urlNavigatedHeightRef.current !== height) {
      const blockHeight = parseInt(height, 10);
      if (!isNaN(blockHeight)) {
        urlNavigatedHeightRef.current = height;
        lastUrlNavTimeRef.current = Date.now();
        // Tell useBlocks which block we want - it will handle placeholder/selection
        setManualHeight(blockHeight);
      }
    }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [height, searchResults]);

  // Scroll the target block card into view after blocks load from URL navigation
  useEffect(() => {
    if (!selectedBlock || !scrollRef.current) return;
    // Only auto-scroll when navigating via URL (within 3s of URL navigation)
    if (Date.now() - lastUrlNavTimeRef.current > 3000) return;
    const card = scrollRef.current.querySelector(`[data-block-id="${selectedBlock.height}"]`);
    if (card) {
      card.scrollIntoView({ behavior: 'smooth', block: 'nearest', inline: 'center' });
    }
  }, [blocks, selectedBlock, scrollRef]);

  // Handle deep linking for wishes, contracts, and proposals
  useEffect(() => {
    const deepLinkId = wishId || contractId || proposalId;
    if (!deepLinkId) return;

    const fetchDeepLink = async () => {
      try {
        let searchId = deepLinkId;
        const headers = {};
        if (auth.apiKey) {
          headers['X-API-Key'] = auth.apiKey;
        }
        
        let proposalData = null;

        // If it's a proposal ID, we might need to find the associated contract first
        if (proposalId) {
          try {
            const propRes = await apiFetch(`/api/smart_contract/proposals/${proposalId}`, { headers });
            if (propRes.ok) {
              proposalData = await propRes.json();
              searchId = proposalData.visible_pixel_hash || 
                         proposalData.metadata?.visible_pixel_hash || 
                         proposalData.metadata?.contract_id || 
                         proposalData.id;
            }
          } catch (e) {
            console.error("Failed to fetch proposal details", e);
          }
        }

        const response = await apiFetch(`/api/search?q=${encodeURIComponent(searchId)}`, { headers });
        const data = await response.json();
        const payload = data?.data || data;
        
        // Prioritize contracts, then inscriptions.
        // For contracts, prefer confirmed status over superseded
        let contract = payload?.contracts?.[0];
        const contracts = payload?.contracts || [];
        
        // Find a confirmed contract if available
        const confirmedContract = contracts.find(c => c.status === 'confirmed');
        if (confirmedContract) {
            contract = confirmedContract;
        }
        
        const inscription = payload?.inscriptions?.[0];
        
        if (contract) {
              const metadata = contract.metadata || {};
              const visiblePixelHash = contract.visible_pixel_hash || metadata.visible_pixel_hash || '';
              const contractId = contract.contract_id || contract.contractId || contract.id;
              
              // Determine image URL based on confirmation status
              // - Confirmed contracts: use stego_image_url from search result (most accurate)
              // - Unconfirmed contracts: use /uploads/[visible_pixel_hash]
              let imageUrl = '';
              const status = (contract.status || metadata.confirmation_status || '').toLowerCase();
              const confirmedBlockHeight = contract.confirmed_block_height || metadata.confirmed_block_height;
              
              // Use stego_image_url if available (from mcp_contracts table), otherwise fall back to uploads
              if (contract.stego_image_url) {
                imageUrl = contract.stego_image_url.startsWith('http') 
                  ? contract.stego_image_url 
                  : `${CONTENT_BASE}${contract.stego_image_url}`;
              } else if (visiblePixelHash) {
                imageUrl = `${CONTENT_BASE}/uploads/${visiblePixelHash}`;
              }
              
              const wishText = metadata.wish_text || metadata.embedded_message || metadata.message || '';
              const item = {
                id: contractId,
                contract_type: contract.contract_type || 'Smart Contract',
                tx_id: contract.tx_id || '',
                metadata: {
                  ...metadata,
                  visible_pixel_hash: visiblePixelHash,
                  confirmed_block_height: confirmedBlockHeight,
                  is_stego: true,
                },
                image_url: imageUrl,
                mime_type: metadata.content_type || 'image/png',
                text: wishText,
                genesis_block_height: contract.block_height || confirmedBlockHeight || 0,
                block_height: contract.block_height || confirmedBlockHeight || 0,
                status: status || 'pending',
              };
              setSelectedInscription(item);
        } else if (inscription) {
            const item = {
                id: inscription.id,
                contractType: 'Custom Contract',
                capability: 'Data Storage',
                protocol: 'BRC-20',
                apiEndpoints: 0,
                interactions: 0,
                reputation: 'N/A',
                isActive: inscription.status === 'confirmed',
                number: parseInt(inscription.id?.split('_')[1]) || 0,
                address: 'bc1q...',
                genesis_block_height: inscription.blockHeight || 0,
                mime_type: 'text/plain',
                text: inscription.text || '',
                metadata: inscription.metadata || {},
            };
             setSelectedInscription(item);
        } else if (proposalData) {
            // Fallback: If search failed but we have proposal data, create a synthetic item
            const meta = proposalData.metadata || {};
            const stegoId = proposalData.visible_pixel_hash || meta.visible_pixel_hash || meta.contract_id;
            
            // Determine image source based on confirmation status:
            // - If confirmed_block_height exists: use /api/block-image/[height]/[tx_id]
            // - If status is pending/approved: use /uploads/[visible_pixel_hash]
            // - Otherwise: use block-image as fallback
            const confirmedBlockHeight = meta.confirmed_block_height;
            const confirmedTxid = meta.confirmed_txid || meta.tx_id;
            let imageUrl = null;
            
            if (stegoId) {
              if (confirmedBlockHeight && confirmedTxid) {
                imageUrl = `${CONTENT_BASE}/api/block-image/${confirmedBlockHeight}/${confirmedTxid}`;
              } else if (['pending', 'approved'].includes((proposalData.status || '').toLowerCase())) {
                imageUrl = `${CONTENT_BASE}/uploads/${stegoId}`;
              } else {
                // Fallback: use uploads (will work if the image was uploaded)
                imageUrl = `${CONTENT_BASE}/uploads/${stegoId}`;
              }
            }

            const item = {
                id: stegoId || proposalData.id,
                contract_type: 'Steganographic Contract', // Ensure it looks like a contract
                metadata: {
                    ...meta,
                    visible_pixel_hash: proposalData.visible_pixel_hash,
                    contract_id: meta.contract_id,
                    confirmed_block_height: confirmedBlockHeight,
                    wish_text: proposalData.description_md,
                    is_stego: true, // Hint to modal to show stego analysis sections
                    stego_type: 'alpha' // Default assumption if missing
                },
                image_url: imageUrl,
                mime_type: stegoId ? 'image/png' : 'application/json',
                text: proposalData.description_md || proposalData.title || '',
                status: proposalData.status,
                genesis_block_height: confirmedBlockHeight || 0
            };
            setSelectedInscription(item);
        } else if (wishId || contractId) {
            // Fallback: Try direct inscription fetch
            try {
                const directRes = await apiFetch(`/api/data/inscriptions/${wishId || contractId}`);
                if (directRes.ok) {
                    const directData = await directRes.json();
                    const ins = directData.inscription || directData;
                    if (ins) {
                        // Determine image URL based on confirmation status
                        const meta = ins.metadata || {};
                        const confirmedBlockHeight = meta.confirmed_block_height;
                        const confirmedTxid = ins.tx_id || ins.id;
                        const visiblePixelHash = meta.visible_pixel_hash || wishId || contractId;
                        
                        let imageUrl = '';
                        if (confirmedBlockHeight && confirmedTxid) {
                            imageUrl = `${CONTENT_BASE}/api/block-image/${confirmedBlockHeight}/${confirmedTxid}`;
                        } else if (visiblePixelHash) {
                            imageUrl = `${CONTENT_BASE}/uploads/${visiblePixelHash}`;
                        }
                        
                        const item = {
                            id: confirmedTxid || ins.id,
                            contractType: ins.is_stego ? 'Smart Contract' : 'Inscription',
                            mime_type: ins.content_type,
                            text: ins.content,
                            metadata: {
                                ...meta,
                                confirmed_block_height: confirmedBlockHeight,
                                visible_pixel_hash: visiblePixelHash
                            },
                            image_url: imageUrl,
                            genesis_block_height: ins.genesis_height || confirmedBlockHeight || 0
                        };
                        setSelectedInscription(item);
                    }
                }
            } catch (e) {
                console.error("Direct fetch failed", e);
            }
        }
      } catch (error) {
        console.error("Deep link fetch failed", error);
      }
    };
    
    fetchDeepLink();
  }, [wishId, contractId, proposalId, auth.apiKey]);

  useEffect(() => {
    const targetHeight = height !== undefined ? parseInt(height, 10) : null;
    // Only hydrate selection from the route when we don't already have one.
    if (!selectedBlock && targetHeight !== null && !Number.isNaN(targetHeight) && blocks.length > 0) {
      const block = blocks.find(b => b.height === targetHeight);
      if (block) {
        setSelectedBlock(block);
        setIsUserNavigating(true);
      }

    }
  }, [height, blocks, selectedBlock, setSelectedBlock, setIsUserNavigating, navigate]);

  useEffect(() => {
    // If we are deep-linking to an item, do not auto-select the pending block
    if (wishId || contractId || proposalId) return;

    if (!blocks.length) return;

    // Auto-select pending block on initial load (both root and /pending routes)
    // Only do this once when nothing is selected yet
    const pendingBlock = blocks.find((b) => b.isFuture);
    if (pendingBlock && !selectedBlock) {
      // Use handleBlockSelect path so manualSelectedHeight pins the tip and
      // selection can be refreshed when the tip height advances.
      originalHandleBlockSelect(pendingBlock);
    }
  }, [blocks, selectedBlock, originalHandleBlockSelect, wishId, contractId, proposalId]);

  // While on /pending, always follow the current future tip as new blocks arrive.
  // Without this, pinning a concrete height makes the old "pending" height stick
  // once that height is mined.
  useEffect(() => {
    if (wishId || contractId || proposalId) return;
    if (location.pathname !== '/pending') return;
    const pendingBlock = blocks.find((b) => b.isFuture);
    if (!pendingBlock) return;
    if (
      selectedBlock?.height !== pendingBlock.height ||
      !selectedBlock?.isFuture
    ) {
      originalHandleBlockSelect(pendingBlock);
    }
  }, [
    blocks,
    location.pathname,
    selectedBlock?.height,
    selectedBlock?.isFuture,
    originalHandleBlockSelect,
    wishId,
    contractId,
    proposalId,
  ]);

  // Redirect / to /pending if no block is selected
  useEffect(() => {
    if (!selectedBlock && height === undefined && blocks.length > 0) {
      navigate('/pending', { replace: true });
    }
  }, [selectedBlock, height, blocks.length, navigate]);

  // If selection and route diverge (race between click and router), force the route to the selected block.
  // Future/pending selection always uses /pending — never /block/{tipHeight} — so a newly
  // mined block does not steal focus via a stale height in the URL.
  // Strictly AVOID this if we are on a deep-link route or just did URL-driven navigation.
  useEffect(() => {
    if (wishId || contractId || proposalId) return;
    // Skip if we just did URL-driven navigation (within last 500ms)
    if (Date.now() - lastUrlNavTimeRef.current < 500) return;

    if (!selectedBlock) return;

    if (selectedBlock.isFuture) {
      if (location.pathname !== '/pending') {
        navigate('/pending', { replace: true });
        setIsUserNavigating(false);
      }
      return;
    }

    const currentHeight = height !== undefined ? parseInt(height, 10) : null;
    if (currentHeight !== selectedBlock.height) {
      navigate(`/block/${selectedBlock.height}`, { replace: true });
      // Clear the user navigation flag once the route is synced
      setIsUserNavigating(false);
    }
  }, [selectedBlock, height, navigate, setIsUserNavigating, wishId, contractId, proposalId, location.pathname]);

  useEffect(() => {
    if (!hasMoreImages || !sentinelRef.current) return;

    const sentinel = sentinelRef.current;
    const observer = new IntersectionObserver(
      ([entry]) => {
        if (entry.isIntersecting) {
          loadMoreInscriptions();
        }
      },
      { threshold: 1.0 }
    );

    observer.observe(sentinel);

    return () => {
      observer.unobserve(sentinel);
    };
  }, [hasMoreImages, loadMoreInscriptions]);



  // Stop auto-scrolling; only user-driven navigation
  useEffect(() => {
    if (isUserNavigating) {
      setIsUserNavigating(false);
    }
  }, [selectedBlock, isUserNavigating, setIsUserNavigating]);

  const handleSearch = async (query) => {
    if (query.trim() === '') {
      setSearchResults(null);
      return;
    }

    try {
      const response = await apiFetch(`/api/search?q=${encodeURIComponent(query)}`);
      const data = await response.json();
      const payload = data?.data || data;
      setSearchResults(payload);
    } catch (error) {
      console.error('Search error:', error);
      setSearchResults({ inscriptions: [], blocks: [] });
    }
  };

  const clearSearch = () => {
    setSearchQuery('');
    setSearchResults(null);
  };

  const copyToClipboard = async (text) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedText(text);
      setTimeout(() => setCopiedText(''), 2000);
    } catch (error) {
      console.error('Failed to copy:', error);
    }
  };

  const handleInscribeSuccess = () => {
    refreshBlocks();
    setPendingRefreshKey((prev) => prev + 1);
  };



  const renderInlineSearch = () => {
    if (searchResults === null) return null;

    const inscriptionResults = searchResults?.inscriptions || [];
    const transactionResults = searchResults?.transactions || [];
    const blockResults = searchResults?.blocks || [];
    const contractResults = searchResults?.contracts || [];
    const proposalResults = searchResults?.proposals || [];
    
    const hasResults =
      (inscriptionResults && inscriptionResults.length > 0) ||
      (transactionResults && transactionResults.length > 0) ||
      (blockResults && blockResults.length > 0) ||
      (contractResults && contractResults.length > 0) ||
      (proposalResults && proposalResults.length > 0);
    if (!hasResults) return null;

    const onSelectBlock = (block) => {
      navigate(`/block/${block.block_height || block.height}`);
      clearSearch();
    };

    const onSelectInscription = (tx) => {
      if (tx.block_height) {
        navigate(`/block/${tx.block_height}`);
      }
      clearSearch();
    };

    const onSelectTransaction = (tx) => {
      if (tx.block_height) {
        navigate(`/block/${tx.block_height}`);
      }
      clearSearch();
    };

    const onSelectContract = (contract) => {
      navigate(`/contract/${contract.contract_id || contract.id}`);
      clearSearch();
    };

    const onSelectProposal = (proposal) => {
      navigate(`/proposal/${proposal.proposal_id || proposal.id}`);
      clearSearch();
    };

    return (
      <div className="absolute mt-2 w-[min(24rem,calc(100vw-2rem))] max-w-[calc(100vw-2rem)] max-h-96 overflow-y-auto overflow-x-hidden dropdown-menu rounded-lg shadow-lg z-50">
        {inscriptionResults.length > 0 && (
          <div className="p-3 border-b border-white/10">
            <div className="text-xs uppercase tracking-wide text-secondary mb-2">Inscriptions</div>
            <div className="space-y-2">
              {inscriptionResults.slice(0, 5).map((tx, idx) => (
                <button
                  key={`ins-${idx}`}
                  onClick={() => onSelectInscription(tx)}
                  className="w-full text-left p-2 rounded bg-white/5 hover:bg-white/10 transition-colors"
                >
                  <div className="flex items-center justify-between text-xs mb-1">
                    <span className="px-2 py-0.5 rounded bg-yellow-600 text-white text-[11px]">Inscription</span>
                    <span className="text-secondary">{tx.status || 'confirmed'}</span>
                  </div>
                  <div className="text-primary font-mono text-xs break-all">{tx.id}</div>
                  {tx.text && <div className="text-secondary text-xs truncate mt-1">{tx.text}</div>}
                </button>
              ))}
            </div>
          </div>
        )}
        {transactionResults.length > 0 && (
          <div className="p-3 border-b border-white/10">
            <div className="text-xs uppercase tracking-wide text-secondary mb-2">Transactions</div>
            <div className="space-y-2">
              {transactionResults.slice(0, 5).map((tx, idx) => (
                <button
                  key={`tx-${idx}`}
                  onClick={() => onSelectTransaction(tx)}
                  className="w-full text-left p-2 rounded bg-white/5 hover:bg-white/10 transition-colors"
                >
                  <div className="flex items-center justify-between text-xs mb-1">
                    <span className="px-2 py-0.5 rounded bg-blue-600 text-white text-[11px]">Transaction</span>
                    <span className="text-secondary">{tx.status || 'confirmed'}</span>
                  </div>
                  <div className="text-primary font-mono text-xs break-all">{tx.id}</div>
                  {tx.text && <div className="text-secondary text-xs truncate mt-1">{tx.text}</div>}
                </button>
              ))}
            </div>
          </div>
        )}
        {contractResults.length > 0 && (
          <div className="p-3 border-b border-white/10">
            <div className="text-xs uppercase tracking-wide text-secondary mb-2">Contracts</div>
            <div className="space-y-2">
              {contractResults.slice(0, 5).map((contract, idx) => (
                <button
                  key={`ctr-${idx}`}
                  onClick={() => onSelectContract(contract)}
                  className="w-full text-left p-2 rounded bg-white/5 hover:bg-white/10 transition-colors"
                >
                  <div className="flex items-center justify-between text-xs mb-1">
                    <span className="px-2 py-0.5 rounded bg-emerald-600 text-white text-[11px]">Contract</span>
                    <span className="text-emerald-500 font-bold">{contract.status || 'open'}</span>
                  </div>
                  <div className="text-primary font-mono text-xs break-all">
                    {contract.contract_id || contract.id}
                  </div>
                  {contract.title && <div className="text-secondary text-xs truncate mt-1">{contract.title}</div>}
                </button>
              ))}
            </div>
          </div>
        )}
        {proposalResults.length > 0 && (
          <div className="p-3 border-b border-white/10">
            <div className="text-xs uppercase tracking-wide text-secondary mb-2">Proposals</div>
            <div className="space-y-2">
              {proposalResults.slice(0, 5).map((proposal, idx) => (
                <button
                  key={`prop-${idx}`}
                  onClick={() => onSelectProposal(proposal)}
                  className="w-full text-left p-2 rounded bg-white/5 hover:bg-white/10 transition-colors"
                >
                  <div className="flex items-center justify-between text-xs mb-1">
                    <span className="px-2 py-0.5 rounded bg-purple-600 text-white text-[11px]">Proposal</span>
                    <span className="text-purple-400 font-bold">{proposal.status || 'pending'}</span>
                  </div>
                  <div className="text-primary font-mono text-xs break-all">
                    {proposal.proposal_id || proposal.id}
                  </div>
                  {proposal.title && <div className="text-secondary text-xs truncate mt-1">{proposal.title}</div>}
                </button>
              ))}
            </div>
          </div>
        )}
        {blockResults.length > 0 && (
          <div className="p-3">
            <div className="text-xs uppercase tracking-wide text-secondary mb-2">Blocks</div>
            <div className="space-y-2">
              {blockResults.slice(0, 5).map((b, idx) => (
                <button
                  key={`blk-${idx}`}
                  onClick={() => onSelectBlock(b)}
                  className="w-full text-left p-2 rounded bg-white/5 hover:bg-white/10 transition-colors"
                >
                  <div className="flex items-center justify-between text-xs mb-1">
                    <span className="px-2 py-0.5 rounded bg-primary text-white text-[11px]">Block</span>
                    <span className="text-secondary">{b.tx_count || 0} tx</span>
                  </div>
                  <div className="text-primary font-mono text-xs break-all">
                    #{b.block_height || b.height} • {b.id}
                  </div>
                  {b.timestamp && (
                    <div className="text-secondary text-[11px] mt-1">
                      {new Date(b.timestamp * 1000).toLocaleString()}
                    </div>
                  )}
                </button>
              ))}
            </div>
          </div>
        )}
      </div>
    );
  };

  return (
    <div className="bg-app-main text-primary" style={{ display: 'grid', gridTemplateRows: 'auto 1fr auto', minHeight: '100vh' }}>
      <AppHeader
        onInscribe={() => setShowInscribeModal(true)}
        showSearch
        searchQuery={searchQuery}
        onSearchChange={(value) => {
          setSearchQuery(value);
          handleSearch(value);
        }}
        onClearSearch={clearSearch}
        renderInlineSearch={renderInlineSearch}
        showTextToggle
        hideText={hideText}
        onToggleText={() => {
          if (!isSignedIn) return;
          setHideText((value) => !value);
        }}
        hideImages={hideImages}
        onToggleImages={() => {
          if (!isSignedIn) return;
          setHideImages((value) => !value);
        }}
        hideCleanBlocks={hideCleanBlocks}
        onToggleCleanBlocks={() => {
          if (!isSignedIn) return;
          setHideCleanBlocks((value) => {
            const next = !value;
            writeHideCleanBlocks(next);
            return next;
          });
        }}
      />

      <div style={{ minHeight: 0, overflow: 'auto', display: 'flex', flexDirection: 'column' }}>
        <div style={{ position: 'relative' }}>
        <div
          id="block-scroll"
          ref={scrollRef}
          className="flex gap-4 overflow-x-auto whitespace-nowrap py-6 px-6 border-b border-white/5"
          onScroll={(e) => {
            const el = e.currentTarget;
            updateRailFades();
            // Load older blocks when scrolling right to the end
            if (el.scrollLeft + el.clientWidth >= el.scrollWidth - 80) {
              loadMoreBlocks();
            }
            // Load newer blocks when scrolling left to the beginning
            if (el.scrollLeft <= 50 && hasNewer) {
              loadNewerBlocks();
            }
          }}
        >
          {railBlocks.map((block, index) => (
            <BlockCard
              key={`${block.height}-${index}`}
              block={block}
              onClick={handleBlockSelect}
              isSelected={selectedBlock?.height === block.height}
              hideImages={hideImages}
            />
          ))}
          {hideCleanBlocks && contractBlockCount === 0 && (
            <div className="flex items-center text-sm text-secondary px-2">
              {isInitializing || hasMoreBlocks
                ? 'Looking for blocks with smart contracts…'
                : 'No blocks with smart contracts yet.'}
            </div>
          )}
        </div>
        {/* Edge fades: scroll-position-driven cue that the rail continues
            past the visible edge (stargate-092e). Inline styles keep the
            positioning independent of the hand-rolled utility set. */}
        <div
          ref={railFadeLeftRef}
          aria-hidden="true"
          className="block-rail-fade"
          style={{
            position: 'absolute',
            top: 0,
            bottom: 0,
            left: 0,
            width: '3rem',
            zIndex: 10,
            opacity: 0,
            transition: 'opacity 200ms ease',
            pointerEvents: 'none',
          }}
        />
        <div
          ref={railFadeRightRef}
          aria-hidden="true"
          className="block-rail-fade-right"
          style={{
            position: 'absolute',
            top: 0,
            bottom: 0,
            right: 0,
            width: '3rem',
            zIndex: 10,
            opacity: 1,
            transition: 'opacity 200ms ease',
            pointerEvents: 'none',
          }}
        />
        </div>

        <div className="w-full px-4 sm:px-6 lg:px-8 xl:px-12 py-8 block-page-content" style={{ flex: 1, minWidth: 0, maxWidth: '100%', overflowX: 'hidden' }}>
          {searchResults !== null ? (
            <div className="mb-8">
              <h2 className="text-4xl font-bold mb-4 text-primary">Search Results</h2>

              {searchResults.inscriptions && searchResults.inscriptions.length > 0 && (
                <div className="mb-8">
                  <h3 className="text-primary text-lg font-semibold border-b-2 border-warning pb-2 inline-block mb-4">
                    Inscriptions
                  </h3>
                  <div className="space-y-3">
                    {searchResults.inscriptions.map((tx, idx) => (
                      <div
                        key={idx}
                        className="bg-white/5 border border-white/10 rounded-lg p-4 cursor-pointer hover:bg-white/10 transition-colors"
                        onClick={() => {
                          if (tx.block_height) {
                            navigate(`/block/${tx.block_height}`);
                          }
                          clearSearch();
                        }}
                      >
                        <div className="flex justify-between items-start gap-2 mb-3 min-w-0">
                          <div className="flex items-center gap-3 min-w-0 flex-1">
                            <div className="px-3 py-1 rounded text-xs font-semibold bg-yellow-600 text-white flex-shrink-0">
                              Inscription
                            </div>
                            <div className="text-primary font-mono text-sm hash-display-truncate" title={tx.id}>
                              {tx.id}
                            </div>
                          </div>
                          <div className="px-2 py-1 rounded text-xs font-semibold bg-white/5 text-secondary border border-white/10 flex-shrink-0">
                            {tx.status || 'confirmed'}
                          </div>
                        </div>

                        <div className="grid grid-cols-2 gap-4 text-sm">
                          <div>
                            <div className="text-secondary mb-1">Block Height</div>
                            <div className="text-primary">{tx.block_height || '—'}</div>
                          </div>
                          <div>
                            <div className="text-secondary mb-1">Text Length</div>
                            <div className="text-primary">{tx.text?.length || 0} chars</div>
                          </div>
                        </div>

                        <div className="mt-3 text-xs text-secondary">
                          {tx.timestamp
                            ? `Submitted ${new Date(tx.timestamp * 1000).toLocaleString()}`
                            : 'Submitted —'}
                        </div>
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {searchResults.transactions && searchResults.transactions.length > 0 && (
                <div className="mb-8">
                  <h3 className="text-primary text-lg font-semibold border-b-2 border-blue-500 pb-2 inline-block mb-4">
                    Transactions
                  </h3>
                  <div className="space-y-3">
                    {searchResults.transactions.map((tx, idx) => (
                      <div
                        key={idx}
                        className="bg-white/5 border border-white/10 rounded-lg p-4 cursor-pointer hover:bg-white/10 transition-colors"
                        onClick={() => {
                          if (tx.block_height) {
                            navigate(`/block/${tx.block_height}`);
                          }
                          clearSearch();
                        }}
                      >
                        <div className="flex justify-between items-start gap-2 mb-3 min-w-0">
                          <div className="flex items-center gap-3 min-w-0 flex-1">
                            <div className="px-3 py-1 rounded text-xs font-semibold bg-blue-600 text-white flex-shrink-0">
                              Transaction
                            </div>
                            <div className="text-primary font-mono text-sm hash-display-truncate" title={tx.id}>
                              {tx.id}
                            </div>
                          </div>
                          <div className="px-2 py-1 rounded text-xs font-semibold bg-white/5 text-secondary border border-white/10 flex-shrink-0">
                            {tx.status || 'confirmed'}
                          </div>
                        </div>

                        <div className="grid grid-cols-2 gap-4 text-sm">
                          <div>
                            <div className="text-secondary mb-1">Block Height</div>
                            <div className="text-primary">{tx.block_height || '—'}</div>
                          </div>
                          <div>
                            <div className="text-secondary mb-1">Type</div>
                            <div className="text-primary">{tx.type || 'transaction'}</div>
                          </div>
                        </div>

                        {tx.text && (
                          <div className="mt-3 text-xs text-secondary truncate">
                            {tx.text}
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {searchResults.contracts && searchResults.contracts.length > 0 && (
                <div className="mb-8">
                  <h3 className="text-secondary text-lg font-semibold border-b-2 border-success pb-2 inline-block mb-4">
                    Contracts
                  </h3>
                  <div className="space-y-3">
                    {searchResults.contracts.map((contract, idx) => (
                      <div
                        key={`contract-${idx}`}
                        className="bg-white/5 border border-white/10 rounded-lg p-4 cursor-pointer hover:bg-white/10 transition-colors"
                        onClick={() => {
                          navigate(`/contract/${contract.contract_id || contract.id}`);
                          clearSearch();
                        }}
                      >
                        <div className="flex justify-between items-start gap-2 mb-3 min-w-0">
                          <div className="flex items-center gap-3 min-w-0 flex-1">
                            <div className="px-3 py-1 rounded text-xs font-semibold bg-emerald-600 text-white flex-shrink-0">
                              Contract
                            </div>
                            <div
                              className="text-primary font-mono text-sm hash-display-truncate"
                              title={contract.contract_id || contract.id}
                            >
                              {contract.contract_id || contract.id}
                            </div>
                          </div>
                          <div className="px-2 py-1 rounded text-xs font-semibold bg-white/5 text-secondary border border-white/10 flex-shrink-0">
                            {contract.status || 'open'}
                          </div>
                        </div>

                        <div className="grid grid-cols-2 gap-4 text-sm">
                          <div>
                            <div className="text-secondary mb-1">Block</div>
                            <div className="text-primary">
                              {contract.block_height || '—'}
                            </div>
                          </div>
                          <div>
                            <div className="text-secondary mb-1">Budget</div>
                            <div className="text-primary font-mono truncate">
                              {contract.budget_sats ? `${contract.budget_sats} sats` : '—'}
                            </div>
                          </div>
                        </div>

                        {contract.title && (
                          <div className="mt-3 text-xs text-secondary truncate">
                            {contract.title}
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {searchResults.proposals && searchResults.proposals.length > 0 && (
                <div className="mb-8">
                  <h3 className="text-purple-400 text-lg font-semibold border-b-2 border-purple-500 pb-2 inline-block mb-4">
                    Proposals
                  </h3>
                  <div className="space-y-3">
                    {searchResults.proposals.map((proposal, idx) => (
                      <div
                        key={`proposal-${idx}`}
                        className="bg-white/5 border border-white/10 rounded-lg p-4 cursor-pointer hover:bg-white/10 transition-colors"
                        onClick={() => {
                          navigate(`/proposal/${proposal.proposal_id || proposal.id}`);
                          clearSearch();
                        }}
                      >
                        <div className="flex justify-between items-start gap-2 mb-3 min-w-0">
                          <div className="flex items-center gap-3 min-w-0 flex-1">
                            <div className="px-3 py-1 rounded text-xs font-semibold bg-purple-600 text-white flex-shrink-0">
                              Proposal
                            </div>
                            <div
                              className="text-primary font-mono text-sm hash-display-truncate"
                              title={proposal.proposal_id || proposal.id}
                            >
                              {proposal.proposal_id || proposal.id}
                            </div>
                          </div>
                          <div className="px-2 py-1 rounded text-xs font-semibold bg-white/5 text-purple-400 border border-white/10 flex-shrink-0">
                            {proposal.status || 'pending'}
                          </div>
                        </div>

                        <div className="grid grid-cols-2 gap-4 text-sm">
                          <div>
                            <div className="text-secondary mb-1">Title</div>
                            <div className="text-primary truncate">{proposal.title || '—'}</div>
                          </div>
                          <div>
                            <div className="text-secondary mb-1">Budget</div>
                            <div className="text-primary font-mono truncate">
                              {proposal.budget_sats ? `${proposal.budget_sats} sats` : '—'}
                            </div>
                          </div>
                        </div>

                        {proposal.visible_pixel_hash && (
                          <div
                            className="mt-3 text-xs text-secondary hash-display-truncate"
                            title={proposal.visible_pixel_hash}
                          >
                            Pixel Hash: {proposal.visible_pixel_hash}
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {searchResults.blocks && searchResults.blocks.length > 0 && (
                <div className="mb-8">
                  <h3 className="text-primary text-lg font-semibold border-b-2 border-indigo-500 pb-2 inline-block mb-4">
                    Blocks
                  </h3>
                  <div className="space-y-3">
                    {searchResults.blocks.map((b, idx) => (
                      <div
                        key={`block-${idx}`}
                        className="bg-white/5 border border-white/10 rounded-lg p-4 cursor-pointer hover:bg-white/10 transition-colors"
                        onClick={() => {
                          navigate(`/block/${b.block_height || b.height}`);
                          clearSearch();
                        }}
                      >
                        <div className="flex justify-between items-start mb-3">
                          <div className="flex items-center gap-3">
                            <div className="px-3 py-1 rounded text-xs font-semibold bg-indigo-600 text-white">
                              Block
                            </div>
                            <div className="text-primary font-mono text-sm">
                              #{b.block_height || b.height}
                            </div>
                          </div>
                          <div className="px-2 py-1 rounded text-xs font-semibold bg-white/5 text-secondary border border-white/10">
                            {b.tx_count || 0} tx
                          </div>
                        </div>

                        <div className="text-xs text-secondary font-mono truncate">
                          {b.id}
                        </div>

                        {b.timestamp && (
                          <div className="mt-3 text-xs text-secondary">
                            {new Date(b.timestamp * 1000).toLocaleString()}
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {(!searchResults.inscriptions || searchResults.inscriptions.length === 0) &&
               (!searchResults.transactions || searchResults.transactions.length === 0) &&
               (!searchResults.contracts || searchResults.contracts.length === 0) &&
               (!searchResults.proposals || searchResults.proposals.length === 0) &&
               (!searchResults.blocks || searchResults.blocks.length === 0) && (
                <div className="text-center py-8 text-secondary">
                  No results found for "{searchQuery}"
                </div>
              )}
            </div>
          ) : isEarlyScanning && !selectedBlock?.isFuture ? (
            <div className="flex flex-col items-center justify-center py-20 text-center">
              <div className="sync-pulse-ring mb-8">
                <div className="text-6xl">&#x26D3;</div>
              </div>
              <h2 className="text-3xl font-bold mb-3 text-primary">
                {isInitializing ? 'Connecting to Bitcoin Network' : 'Waiting for Blocks'}
              </h2>
              <p className="text-secondary text-lg mb-6 max-w-md">
                {isInitializing
                  ? 'Establishing connection to your Bitcoin node and checking network status...'
                  : 'Your node is syncing and processing blocks. Blocks will appear here automatically as they are scanned.'}
              </p>
              <div className="flex items-center gap-3 text-secondary text-sm mb-12">
                <div className="spinner border-2" style={{ width: '1rem', height: '1rem' }} />
                <span>{isInitializing ? 'Initializing...' : 'Waiting for first blocks...'}</span>
              </div>
              <div className="card p-6 max-w-sm text-left">
                <h3 className="text-sm font-semibold text-primary mb-3">What's happening?</h3>
                <ul className="space-y-2 text-xs text-secondary">
                  <li className="flex items-start gap-2">
                    <span className="text-success mt-0.5">&#x2713;</span>
                    <span>Starlight is connected to your Bitcoin node</span>
                  </li>
                  <li className="flex items-start gap-2">
                    <span className="sync-dot">&#x25CF;</span>
                    <span>Block scanner is processing the chain</span>
                  </li>
                  <li className="flex items-start gap-2">
                    <span className="text-secondary mt-0.5">&#x25CB;</span>
                    <span>Blocks and contracts will be indexed</span>
                  </li>
                </ul>
                <p className="text-xs text-secondary mt-4 border-t border-white/10 pt-3">
                  This is normal on a fresh install. Content will appear automatically once scanning catches up.
                </p>
              </div>
            </div>
          ) : selectedBlock && (
            <>
              <div className="mb-8 block-detail-header">
                <h2 className="text-4xl font-bold mb-4 text-primary">Block {selectedBlock.height}</h2>
                <div className="block-hash-row text-sm">
                  <span
                    className="text-secondary block-hash-text"
                    title={selectedBlock.hash}
                  >
                    {selectedBlock.hash}
                  </span>
                  {copiedText === selectedBlock.hash ? (
                    <Check className="w-4 h-4 text-success block-hash-copy" aria-label="Copied block hash" />
                  ) : (
                    <Copy
                      className="w-4 h-4 text-secondary hover:text-primary cursor-pointer block-hash-copy"
                      onClick={() => copyToClipboard(selectedBlock.hash)}
                      aria-label="Copy block hash"
                    />
                  )}
                </div>
                <div className="text-secondary text-sm mt-2">
                  {new Date(selectedBlock.timestamp * 1000).toLocaleString()} ({formatTimeAgo(selectedBlock.timestamp)})
                </div>
                {!isPendingView && pendingTip && (
                  <button
                    type="button"
                    onClick={() => handleBlockSelect(pendingTip)}
                    className="inline-flex items-center gap-1 mt-4 text-sm font-semibold text-secondary cursor-pointer bg-transparent border-none p-0 hover:text-starlight-blue"
                  >
                    <span aria-hidden="true">&#8592;</span>
                    Open Contracts
                  </button>
                )}
              </div>

              {isPendingView ? (
                <OpenContractsView
                  setSelectedInscription={setSelectedInscription}
                  refreshKey={pendingRefreshKey}
                />
              ) : (
                <div className="mb-4">
                  <div className="mb-6">
                    <h3 className="text-primary text-lg font-bold border-b-2 border-indigo-500 pb-2 inline-block">
                      Smart Contracts
                    </h3>
                  </div>
                  {inscriptionsError && (
                    <div className="mb-4 rounded-lg border border-error bg-error/10 text-error px-4 py-3 text-sm">
                      {inscriptionsError}
                    </div>
                  )}

                   {filteredInscriptions.length === 0 && isLoadingInscriptions && (
                     <div className="contracts-grid">
                       {Array.from({ length: 6 }).map((_, i) => (
                         <div key={i} className="aspect-square rounded-2xl bg-white/5 animate-pulse" />
                       ))}
                     </div>
                   )}

                   {filteredInscriptions.length === 0 && !isLoadingInscriptions && (
                      <div className="text-secondary py-6">
                        No inscriptions found for this block.
                      </div>
                    )}

                     {filteredInscriptions.length > 0 && (
                       <div className="contracts-grid">
                         {filteredInscriptions.map((inscription, idx) => (
                             <InscriptionCard
                               key={idx}
                               inscription={inscription}
                               onClick={setSelectedInscription}
                             />
                         ))}
                          {hasMoreImages && (
                            <div ref={sentinelRef} className="flex justify-center py-8 col-span-full">
                              <div className="spinner border-2" />
                            </div>
                          )}
                       </div>
                     )}
                </div>
              )}
            </>
          )}
        </div>

{/* Intelligent Footer: only shows when reached end of content */}
        {!hasMoreImages && blocks.length > 0 && (
          <footer className="nav-glass border-t border-white/5 shrink-0 app-footer-bar">
            <div className="container mx-auto px-6 flex items-center justify-between w-full h-full">
              <div className="flex flex-row items-center gap-2">
                <i className="icon-starlight header-logo-icon" style={{ width: '1.25rem', height: '1.25rem' }} />
                <span className="text-lg font-bold text-gradient-starlight leading-none">Starlight</span>
              </div>

              <div className="flex flex-row items-center gap-4">
                <a
                  href="https://github.com/macroadster"
                  target="_blank"
                  rel="noopener noreferrer"
                  className="nav-link p-0 text-muted"
                  title="GitHub"
                >
                  <BrandIcon className="w-5 h-5">
                    <path d="M15 22v-4a4.8 4.8 0 0 0-1-3.5c3 0 6-2 6-5.5.08-1.25-.27-2.48-1-3.5.28-1.15.28-2.35 0-3.5 0 0-1 0-3 1.5-2.64-.5-5.36-.5-8 0C6 2 5 2 5 2c-.3 1.15-.3 2.35 0 3.5A5.403 5.403 0 0 0 4 9c0 3.5 3 5.5 6 5.5-.39.49-.68 1.05-.85 1.65-.17.6-.22 1.23-.15 1.85v4" />
                    <path d="M9 18c-4.51 2-5-2-7-2" />
                  </BrandIcon>
                </a>
                <a
                  href="https://x.com/howssatoshi"
                  target="_blank"
                  rel="noopener noreferrer"
                  className="nav-link p-0 text-muted"
                  title="X (Twitter)"
                >
                  <span className="text-xl font-bold leading-none">𝕏</span>
                </a>
                <a
                  href="https://www.linkedin.com/in/eric-yang-182a377/"
                  target="_blank"
                  rel="noopener noreferrer"
                  className="nav-link p-0 text-muted"
                  title="LinkedIn"
                >
                  <BrandIcon className="w-5 h-5">
                    <path d="M16 8a6 6 0 0 1 6 6v7h-4v-7a2 2 0 0 0-2-2 2 2 0 0 0-2 2v7h-4v-7a6 6 0 0 1 6-6z" />
                    <rect width="4" height="12" x="2" y="9" />
                    <circle cx="4" cy="4" r="2" />
                  </BrandIcon>
                </a>
              </div>

                <a href="/mcp/docs" className="nav-link text-muted text-sm hover:text-primary whitespace-nowrap hidden md:block">
                  💡 Are you a builder? Try our API!
                </a>
             </div>
          </footer>
        )}
       </div>

      <Suspense fallback={null}>
        {showInscribeModal && (
          <InscribeModal
            onClose={() => setShowInscribeModal(false)}
            onSuccess={handleInscribeSuccess}
          />
        )}

        {selectedInscription && (
          <InscriptionModal
            inscription={selectedInscription}
            onClose={() => setSelectedInscription(null)}
            initialTab={proposalId ? 'proposals' : 'content'}
          />
        )}
      </Suspense>
    </div>
  );
}

export default function App() {
  return (
    <AuthProvider>
      <ThemeProvider>
        <Suspense fallback={<RouteFallback />}>
          <Routes>
            <Route path="/" element={<MainContent />} />
            <Route path="/pending" element={<MainContent />} />
            <Route path="/contracts" element={<ContractsPage />} />
            <Route path="/desktop" element={<DesktopPage />} />
            <Route path="/discover" element={<DiscoverPage />} />
            <Route path="/auth" element={<AuthPage />} />
            <Route path="/mcp/docs" element={<McpDocsPage />} />
            <Route path="/docs/*" element={<DocsPage />} />

            {/* Dynamic routes */}
            <Route path="/block/:height" element={<MainContent />} />
            <Route path="/wish/:wishId" element={<MainContent />} />
            <Route path="/contract/:contractId" element={<MainContent />} />
            <Route path="/proposal/:proposalId" element={<MainContent />} />

            {/* Fallback — unknown routes get a real 404 view instead of
                silently rendering the home block view (stargate-c1gx). */}
            <Route path="*" element={<NotFoundPage />} />
          </Routes>
        </Suspense>
      </ThemeProvider>
    </AuthProvider>
  );
}
