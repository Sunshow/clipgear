param(
    [ValidateSet("deps", "frontend", "build", "package", "package-all", "test", "clean")]
    [string]$Target = "package",

    [ValidateSet("x64", "amd64", "arm64")]
    [string]$Arch = "x64",

    [string]$Version = "0.7.0"
)

$ErrorActionPreference = "Stop"
$RepoRoot = Resolve-Path (Join-Path $PSScriptRoot "..\..")
Push-Location $RepoRoot

function Invoke-FrontendInstall {
    if (-not (Test-Path "frontend\node_modules\.modules.yaml")) {
        pnpm --dir frontend install --frozen-lockfile
    }
}

function Invoke-FrontendBuild([string]$CleanVer) {
    Invoke-FrontendInstall
    $env:VITE_APP_VERSION = $CleanVer
    pnpm --dir frontend build
}

function Invoke-PackageArch([string]$RawArch, [string]$CleanVer) {
    $GoArch = if ($RawArch -eq "arm64") { "arm64" } else { "amd64" }
    $ArchLabel = if ($RawArch -eq "arm64") { "arm64" } else { "x64" }
    $OutDir = Join-Path $RepoRoot "build\bin"
    New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

    $WorkDir = Join-Path ([System.IO.Path]::GetTempPath()) ("clipgear-win-" + $ArchLabel + "-" + [System.Guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Force -Path $WorkDir | Out-Null
    $SysoPath = Join-Path $RepoRoot ("cmd\desktop\rsrc_windows_" + $GoArch + ".syso")

    try {
        $IcoPath = Join-Path $WorkDir "ClipGear.ico"
        $ExePath = Join-Path $WorkDir "ClipGear.exe"
        $ZipPath = Join-Path $OutDir ("ClipGear_" + $CleanVer + "_windows_" + $ArchLabel + ".zip")
        $SetupPath = Join-Path $OutDir ("ClipGear_" + $CleanVer + "_windows_" + $ArchLabel + "_setup.exe")

        go run build/windows/gen_winres.go -ico $IcoPath -syso $SysoPath -arch $GoArch -version $CleanVer
        if ($LASTEXITCODE -ne 0) { throw "gen_winres failed" }

        Write-Host "==> Building ClipGear.exe (windows/$GoArch, v$CleanVer)..."
        $env:CGO_ENABLED = "0"
        $env:GOOS = "windows"
        $env:GOARCH = $GoArch
        go build -trimpath -ldflags="-s -w -H=windowsgui -X clipgear/pkg/model.Version=$CleanVer" -o $ExePath ./cmd/desktop
        if ($LASTEXITCODE -ne 0) { throw "go build failed" }
        Remove-Item Env:\GOOS, Env:\GOARCH, Env:\CGO_ENABLED -ErrorAction SilentlyContinue
        Remove-Item -Force $SysoPath -ErrorAction SilentlyContinue

        go run build/windows/gen_winres.go -verify-pe $ExePath -arch $GoArch -zip $ZipPath -zip-exe $ExePath
        if ($LASTEXITCODE -ne 0) { throw "PE verification or zip packaging failed" }
        Write-Host "==> Created $ZipPath"

        $Makensis = Get-Command makensis -ErrorAction SilentlyContinue | Select-Object -ExpandProperty Source -First 1
        if (-not $Makensis) {
            foreach ($Candidate in @("${env:ProgramFiles(x86)}\NSIS\makensis.exe", "${env:ProgramFiles}\NSIS\makensis.exe")) {
                if ($Candidate -and (Test-Path $Candidate)) {
                    $Makensis = $Candidate
                    break
                }
            }
        }
        if ($Makensis) {
            $QuadVer = (go run build/windows/gen_winres.go -print-quad-version -version $CleanVer).Trim()
            & $Makensis -V2 `
                "-DVERSION=$CleanVer" `
                "-DQUAD_VERSION=$QuadVer" `
                "-DARCH_LABEL=$ArchLabel" `
                "-DBIN_PATH=$ExePath" `
                "-DICO_PATH=$IcoPath" `
                "-DOUT_PATH=$SetupPath" `
                (Join-Path $RepoRoot "build\windows\installer.nsi")
            if ($LASTEXITCODE -ne 0) { throw "makensis failed" }
            Write-Host "==> Created $SetupPath"
        } else {
            Write-Host "==> Skipping NSIS installer (makensis not found)"
        }
    } finally {
        Remove-Item -Force $SysoPath -ErrorAction SilentlyContinue
        Remove-Item -Recurse -Force $WorkDir -ErrorAction SilentlyContinue
    }
}

try {
    $CleanVersion = $Version.TrimStart("v")
    switch ($Target) {
        "deps" {
            Invoke-FrontendInstall
            go mod download
        }
        "frontend" {
            Invoke-FrontendBuild $CleanVersion
        }
        "build" {
            Invoke-FrontendBuild $CleanVersion
            New-Item -ItemType Directory -Force -Path "bin" | Out-Null
            $GoArch = if ($Arch -eq "arm64") { "arm64" } else { "amd64" }
            $SysoPath = "cmd\desktop\rsrc_windows_$GoArch.syso"
            try {
                go run build/windows/gen_winres.go -syso $SysoPath -arch $GoArch -version $CleanVersion
                $env:CGO_ENABLED = "0"
                $env:GOOS = "windows"
                $env:GOARCH = $GoArch
                go build -trimpath -ldflags="-s -w -H=windowsgui -X clipgear/pkg/model.Version=$CleanVersion" -o "bin\ClipGear.exe" ./cmd/desktop
                if ($LASTEXITCODE -ne 0) { throw "go build failed" }
            } finally {
                Remove-Item Env:\GOOS, Env:\GOARCH, Env:\CGO_ENABLED -ErrorAction SilentlyContinue
                Remove-Item -Force $SysoPath -ErrorAction SilentlyContinue
            }
            Write-Host "==> Built bin\ClipGear.exe"
        }
        "package" {
            Invoke-FrontendBuild $CleanVersion
            Invoke-PackageArch $Arch $CleanVersion
        }
        "package-all" {
            Invoke-FrontendBuild $CleanVersion
            Invoke-PackageArch "x64" $CleanVersion
            Invoke-PackageArch "arm64" $CleanVersion
        }
        "test" {
            Invoke-FrontendInstall
            pnpm --dir frontend test
            if ($LASTEXITCODE -ne 0) { throw "frontend tests failed" }
            Invoke-FrontendBuild $CleanVersion
            go test -count=1 ./...
            if ($LASTEXITCODE -ne 0) { throw "go tests failed" }
        }
        "clean" {
            Remove-Item -Recurse -Force "bin", "build\bin", "frontend\dist" -ErrorAction SilentlyContinue
            Remove-Item -Force "cmd\desktop\*.syso" -ErrorAction SilentlyContinue
        }
    }
} finally {
    Pop-Location
}
