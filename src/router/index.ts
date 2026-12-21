import { createRouter, createWebHistory } from "vue-router";
import { useUsersStore } from "@/stores/users";

const scrollPositions = Object(null);

const router = createRouter({
    history: createWebHistory(),
    routes: [
        {
          path: '/',
          name: 'home',
          component: () => import('@/views/DrivePage.vue')
        },
        {
            path: '/login',
            name: 'login',
            component: () => import('@/views/LoginPage.vue'),
            meta: { allowAnonymous: true },
        },
        {
            path: '/signup',
            name:'signup',
            component: () => import('@/views/SignUpPage.vue'),
            meta: { allowAnonymous: true },
        },
        {
            path: '/drive',
            name: 'drive',
            component: () => import('@/views/DrivePage.vue'),
        },
        {
            path: '/logout',
            name: 'logout',
            component: () => import('@/views/LogoutPage.vue')
        },
        {
            path: '/profile',
            name: 'profile',
            component: () => import('@/views/ProfilePage.vue'),
        },
        {
            path: '/sessions',
            name: 'sessions',
            component: () => import('@/views/SessionsPage.vue'),
        },
        {
            path: '/tokens',
            name: 'api-tokens',
            component: () => import('@/views/ApiTokensPage.vue'),
        },
        {
            path: '/admin',
            name: 'admin',
            component: () => import('@/views/AdminPage.vue'),
            meta: { requiresAdmin: true },
        },
        {
            path: '/admin/audit',
            name: 'audit',
            component: () => import('@/views/AuditPage.vue'),
            meta: { requiresAdmin: true },
        },
        {
            path: '/share/:token',
            name: 'share',
            component: () => import('@/views/SharePage.vue'),
            meta: { allowAnonymous: true },
        },
        {
            path: '/share/folder/:token',
            name: 'share-folder',
            component: () => import('@/views/ShareFolderPage.vue'),
            meta: { allowAnonymous: true },
        },
        {
            path: '/forgot-password',
            name: 'forgot-password',
            component: () => import('@/views/ForgotPasswordPage.vue'),
            meta: { allowAnonymous: true },
        },
        {
            path: '/reset-password',
            name: 'reset-password',
            component: () => import('@/views/ResetPasswordPage.vue'),
            meta: { allowAnonymous: true },
        },
        {
            path: '/shares',
            name: 'shares',
            component: () => import('@/views/SharesPage.vue'),
        },
        {
            path: '/shared',
            name: 'shared-with-me',
            component: () => import('@/views/SharedWithMePage.vue'),
        },
        {
            path: '/storage',
            name: 'storage',
            component: () => import('@/views/StoragePage.vue'),
        },
        {
            path: '/trash',
            name: 'trash',
            component: () => import('@/views/TrashPage.vue'),
        },
    ],
    scrollBehavior(to, from, savedPosition) {
        if (savedPosition && scrollPositions[to.path] !== undefined) {
            document.documentElement.scrollTop = scrollPositions[to.path];
        } else {
            document.documentElement.scrollTop = 0;
        }
    },
});

router.beforeEach(async (to, from, next) => {
    const store = useUsersStore();

    if (document.documentElement.classList.contains("app-not-launched")) {
        await new Promise<void>((resolve) => {
            const observer = new MutationObserver(() => {
                observer.disconnect();
                resolve();
            });

            observer.observe(document.documentElement, { attributes: true });
        });
    }

    if (
        !to.matched.some((record) => record.meta.allowAnonymous) &&
        !store.loggedIn
    ) {
        next({
            name: "login",
            query: { next: to.fullPath },
        });
        return;
    }

    if (
        to.matched.some((record) => record.meta.requiresAdmin) &&
        !store.userData.data.isAdmin
    ) {
        next({ name: "drive" });
        return;
    }

    if (from.path) {
        scrollPositions[from.path] = document.documentElement.scrollTop;
    }

    next();
});

export default router;
