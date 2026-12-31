import '../modules/theme-default';
import '../app.css';
import { mount } from 'svelte';
import Options from './Options.svelte';

import SourceInbox from './SourceInbox.svelte';

const inbox = new URLSearchParams(location.search).get('view') === 'inbox';
if (inbox) document.title = 'Nogon Source Inbox';
mount(inbox ? SourceInbox : Options, { target: document.getElementById('app')! });
