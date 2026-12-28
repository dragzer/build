import type {ReactNode} from 'react';
import SearchBar from '@theme-original/SearchBar';
import useLocalizedSearchAriaLabel from '../useLocalizedSearchAriaLabel';

export default function SearchBarWrapper(props: Record<string, unknown>): ReactNode {
  useLocalizedSearchAriaLabel('input.navbar__search-input');
  return <SearchBar {...props} />;
}
