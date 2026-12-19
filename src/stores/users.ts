import type { LoadableData } from "@/types/base";
import type { User } from "@/types/users";
import api from "@/utils/api";
import { defineStore } from "pinia";
import { ref } from "vue";

const userDataDefault: User = {
    id: 1,
    canLogin: false,
    isAdmin: false,
    quota: 0,
    spaceUsed: 0,
    createdAt: '',
    deletedAt: null,
    email: '',
    firstName: null,
    lastName: null,
    updatedAt: null,
}

export const useUsersStore = defineStore('users', () => {
    const userData = ref<LoadableData<User>>({
        data: userDataDefault,
        loading: false,
    })
    const loggedIn = ref(false);
    const fileSharingEnabled = ref(false);
    const folderSharingEnabled = ref(false);

    async function logIn(data: User) {
        userData.value.data = data;
        loggedIn.value = true;
    }

    // Clears local session state without calling the backend. Use this when
    // a request already told us the session is gone (e.g. a 401), so there's
    // nothing left to invalidate server-side.
    function resetSession() {
        loggedIn.value = false;
        userData.value.data = structuredClone(userDataDefault);
    }

    async function logInAPI(userData: { email: string; password: string }) {
        const response = await api({
            url: "login",
            method: "POST",
            json: userData,
        });

        return response;
    }

    async function createUser(userData: { email: string; firstName: string; lastName: string; password?: string | null; quota: number; isAdmin?: boolean; sendEmail?: boolean }) {
        const response = await api({
            url: "v1/user",
            method: "POST",
            json: userData,
        });

        return response;
    }

    async function logOut() {
        const response = await api({
            url: "v1/logout",
            method: "POST",
        });

        if (!response.ok && response.status != 401) {
          return;
        }

        resetSession();

        return response;
    }

    async function signUp(userData: {email: string; password:string }) {
        const response = await signUpAPI(userData);

        if (response.ok || response.status === 201) {
            await logIn(response.body.user_data);
        }

    return response;
    }

    async function signUpAPI(userData: { email: string; password: string }) {
        const response = await api({
            url: "register",
            method: "POST",
            json: userData,
        });

    return response;
    }

    async function getUsers() {
        const response = await api({
            url: "v1/users",
            method: "GET",
        });

    return response;
    }

    async function getDeletedUsers() {
        const response = await api({
            url: "v1/users/deleted",
            method: "GET",
        });

        return response;
    }

    async function deleteUser(id: number) {
        const response = await api({
            url: `v1/users/${id}`,
            method: "DELETE",
        });

        return response;
    }

    async function purgeUser(id: number) {
        const response = await api({
            url: `v1/users/${id}/purge`,
            method: "DELETE",
        });

        return response;
    }

    async function restoreUser(id: number) {
        const response = await api({
            url: `v1/user/${id}/restore`,
            method: "POST",
        });

        return response;
    }

    async function pullMe() {
        userData.value.loading = true;
        // TODO: Update url based on API endpoint
        const response = await api({ url: 'v1/user/profile' })
        userData.value.loading = false;

        if (response.ok) {
            userData.value.data = response.body as User;
        } else {
            userData.value.error = response.body;
        }

        return response;
    }
    // updateUser edits the user named by req.id, which may be someone else when
    // an admin is editing them. Only the signed-in user's record is kept here.
    // Changing your own email needs currentPassword.
    async function updateUser(req: Partial<Omit<User, 'id'>> & { id: number | string; currentPassword?: string }) {
        userData.value.loading = true;
        const response = await api({ url: `v1/user/${req.id}`, method: 'PATCH', json: req})
        userData.value.loading = false;

        if (response.ok) {
            if (String(req.id) === String(userData.value.data.id)) {
                userData.value.data = response.body as User;
            }
        } else {
            userData.value.error = response.body;
        }

        return response;
    }
    // updatePassword changes the signed-in user's own password. The server
    // checks currentPassword and signs out the user's other sessions.
    async function updatePassword(req: { password: string; currentPassword: string }) {
        const response = await api({ url: 'v1/user/password', method: 'PATCH', json: req })

        return response;
    }

    return {
        userData,
        getUsers,
        getDeletedUsers,
        deleteUser,
        restoreUser,
        purgeUser,
        createUser,
        loggedIn,
        fileSharingEnabled,
        folderSharingEnabled,
        logIn,
        resetSession,
        logInAPI,
        logOut,
        signUpAPI,
        signUp,
        pullMe,
        updateUser,
        updatePassword,
    }
})
