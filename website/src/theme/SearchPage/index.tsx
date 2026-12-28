import type {ReactNode} from 'react';
import SearchPage from '@theme-original/SearchPage';
import useLocalizedSearchAriaLabel from '../useLocalizedSearchAriaLabel';

export default function SearchPageWrapper(props: Record<string, unknown>): ReactNode {
  useLocalizedSearchAriaLabel('input[type="search"][name="q"]');
  return <SearchPage {...props} />;
}
