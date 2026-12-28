import {useEffect} from 'react';
import useDocusaurusContext from '@docusaurus/useDocusaurusContext';

// @easyops-cn/docusaurus-search-local hardcodes aria-label="Search" on its
// search inputs instead of using translate(). Patch the rendered label after
// hydration so Chinese pages expose an accessible Chinese label as well.
export default function useLocalizedSearchAriaLabel(selector: string): void {
  const {i18n} = useDocusaurusContext();
  useEffect(() => {
    const label = i18n.currentLocale === 'en' ? 'Search' : '搜索';
    document.querySelectorAll<HTMLInputElement>(selector).forEach((input) => {
      input.setAttribute('aria-label', label);
    });
  }, [i18n.currentLocale, selector]);
}
