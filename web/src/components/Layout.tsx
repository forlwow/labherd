import { AppShell, Container, Group, Text } from '@mantine/core';
import { Link, Outlet } from 'react-router';
import { useSession } from '../api/useSession';
import { AccountMenu } from './AccountMenu';
import { ColorSchemeToggle } from './ColorSchemeToggle';
import classes from './Layout.module.css';

export function Layout() {
  const session = useSession();
  return (
    <AppShell header={{ height: 52 }} padding="md">
      <AppShell.Header>
        <Container size="xl" h="100%">
          <Group h="100%" gap={4} wrap="nowrap" justify="space-between">
            <Text component={Link} to="/" fw={700} size="lg" c="bright">
              LabHerd
            </Text>
            <Group gap={4} wrap="nowrap">
              <ColorSchemeToggle />
              <AccountMenu key={session.data?.user?.id ?? 'anonymous'} session={session} />
            </Group>
          </Group>
        </Container>
      </AppShell.Header>
      <AppShell.Main className={classes.main}>
        <Container size="xl" px={0}>
          <Outlet context={session} />
        </Container>
      </AppShell.Main>
    </AppShell>
  );
}
