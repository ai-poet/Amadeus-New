import { getStorage, setStorage } from './storage';

type LastPage = 'chat' | 'history';
const LAST_PAGE_KEY = 'amadeus.lastPage';

export function getLastPage(): LastPage {
  return getStorage(LAST_PAGE_KEY) === 'history' ? 'history' : 'chat';
}

export function setLastPage(page: LastPage): void {
  void setStorage(LAST_PAGE_KEY, page);
}
