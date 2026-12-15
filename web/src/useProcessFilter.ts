import { useLocalStorage } from '@mantine/hooks';

export function useProcessFilter() {
  return useLocalStorage({
    key: 'labherd-hide-light-processes',
    defaultValue: false,
    getInitialValueInEffect: false,
  });
}
